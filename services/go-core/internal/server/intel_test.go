package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func TestCatchupRollingOutlineAndExamDDLRadar(t *testing.T) {
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "intel.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	dsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		sys := body.Messages[0].Content
		var content string
		if strings.Contains(sys, "rescue tutor") {
			raw, _ := json.Marshal(map[string]any{
				"summary_zh":            "教授刚刚讲解了 SVD 分解以及下周五的作业截止要求。",
				"key_points":            []string{"任意矩阵都可做奇异值分解", "期中考试会考正交矩阵性质"},
				"terms":                 []map[string]string{{"term_en": "SVD", "term_zh": "奇异值分解"}},
				"suggested_question_en": "Could you clarify why singular values are always non-negative?",
			})
			content = string(raw)
		} else {
			raw, _ := json.Marshal(map[string]any{
				"outline": []map[string]any{
					{"start_ms": 0, "end_ms": 300000, "title_zh": "奇异值分解推导", "summary_zh": "介绍 A=UΣV^T 与几何意义。", "key_terms": []string{"SVD", "orthogonal"}},
					{"start_ms": 300000, "end_ms": 600000, "title_zh": "期中考点与作业安排", "summary_zh": "强调期中考试范围与周五截止的作业。", "key_terms": []string{"midterm", "homework"}},
				},
				"radar": []map[string]any{
					{"kind": "exam_cue", "timestamp_ms": 320000, "quote_en": "This proof will be on the midterm.", "summary_zh": "期中考试必考证明题", "urgency": "high"},
				},
			})
			content = string(raw)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   "deepseek-chat",
			"choices": []map[string]any{{"message": map[string]any{"content": content}}},
			"usage":   map[string]any{"prompt_tokens": 160, "prompt_cache_hit_tokens": 0, "completion_tokens": 80},
		})
	}))
	defer dsSrv.Close()

	r := repo.New(store)
	vault := secrets.NewVault()
	api := New(Dependencies{
		Store:    store,
		Repo:     r,
		DeepSeek: llm.NewDeepSeekClient(dsSrv.URL, r),
		Vault:    vault,
		Token:    "tok-intel",
	})
	ts := httptest.NewServer(api.Handler())
	defer ts.Close()

	course, _ := r.CreateCourse(context.Background(), "MATH 202", "Linear Algebra", "2026 Fall")
	lec, _ := r.CreateLecture(context.Background(), course.ID, "Week 6 SVD", "live")
	_, _ = r.InsertTranscriptSegments(context.Background(), lec.ID, []repo.TranscriptSegment{
		{StartMS: 10000, EndMS: 20000, RawText: "Singular value decomposition works for rectangular matrices."},
		{StartMS: 320000, EndMS: 330000, RawText: "Remember this proof will be on the midterm exam."},
		{StartMS: 360000, EndMS: 370000, RawText: "Homework 4 is due Friday midnight on Gradescope, and office hours are moved to Thursday."},
	})

	// 1. Offline/no-key catchup degrades gracefully without error.
	reqOff, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/lectures/"+lec.ID+"/catchup", bytes.NewReader([]byte(`{"window_minutes":3}`)))
	reqOff.Header.Set("Authorization", "Bearer tok-intel")
	respOff, _ := http.DefaultClient.Do(reqOff)
	var outOff llm.CatchupResult
	_ = json.NewDecoder(respOff.Body).Decode(&outOff)
	respOff.Body.Close()
	if respOff.StatusCode != http.StatusOK || !outOff.Degraded || outOff.DegradedReason != "unconfigured" || len(outOff.KeyPoints) == 0 {
		t.Fatalf("unexpected offline catchup: status=%d out=%+v", respOff.StatusCode, outOff)
	}

	// 2. With DeepSeek key configured, catchup returns structured Chinese rescue summary & logs usage.
	vault.Set(secrets.ProviderDeepSeek, "sk-intel")
	reqAI, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/lectures/"+lec.ID+"/catchup", bytes.NewReader([]byte(`{"window_minutes":5}`)))
	reqAI.Header.Set("Authorization", "Bearer tok-intel")
	respAI, _ := http.DefaultClient.Do(reqAI)
	var outAI llm.CatchupResult
	_ = json.NewDecoder(respAI.Body).Decode(&outAI)
	respAI.Body.Close()
	if respAI.StatusCode != http.StatusOK || outAI.Degraded || outAI.DegradedReason != "" || !strings.Contains(outAI.SummaryZh, "SVD") {
		t.Fatalf("unexpected AI catchup: status=%d out=%+v", respAI.StatusCode, outAI)
	}

	// 3. 5-min rolling outline + exam/DDL radar (AI + local scanner merged).
	reqIntel, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/lectures/"+lec.ID+"/intel?use_ai=true", nil)
	reqIntel.Header.Set("Authorization", "Bearer tok-intel")
	respIntel, _ := http.DefaultClient.Do(reqIntel)
	var intel llm.LiveIntelResult
	_ = json.NewDecoder(respIntel.Body).Decode(&intel)
	respIntel.Body.Close()
	if respIntel.StatusCode != http.StatusOK || !intel.GeneratedWithAI || len(intel.Outline) != 2 {
		t.Fatalf("unexpected intel outline: status=%d intel=%+v", respIntel.StatusCode, intel)
	}
	if len(intel.Radar) < 2 {
		t.Fatalf("expected exam_cue + ddl radar items, got %+v", intel.Radar)
	}
}
