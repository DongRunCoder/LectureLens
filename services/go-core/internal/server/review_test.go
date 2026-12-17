package server

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

type stubDocWorker struct {
	sawVisionHeader string
	calls           int
}

func (s *stubDocWorker) PostJSONWithHeaders(_ context.Context, _ string, _ any, headers map[string]string, out any) error {
	s.calls++
	s.sawVisionHeader = headers["X-Vision-Api-Key"]
	raw, _ := json.Marshal(map[string]any{
		"doc_kind":   "pdf",
		"page_count": 2,
		"pages": []map[string]any{
			{"page_no": 1, "raw_text": "Eigenvalues and eigenvectors", "enhanced_markdown": "", "needs_vision": false, "vision_status": "none", "keywords": []string{"eigenvalues"}},
			{"page_no": 2, "raw_text": "", "enhanced_markdown": "$$A v = \\lambda v$$", "needs_vision": true, "vision_status": "vision_api", "keywords": []string{"lambda"}},
		},
		"vision_usages": []map[string]any{
			{"provider": "qwen", "model": "qwen-vl-plus", "prompt_tokens": 420, "completion_tokens": 60},
		},
	})
	return json.Unmarshal(raw, out)
}

func TestDocumentUploadDedupRepairReviewAndPrivacyToggle(t *testing.T) {
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "review.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	r := repo.New(store)
	vault := secrets.NewVault()
	vault.Set(secrets.ProviderVision, "sk-qwen-secret")
	vault.Set(secrets.ProviderDeepSeek, "sk-ds-secret")

	dsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Messages []struct{ Content string `json:"content"` } `json:"messages"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		var payload struct {
			Segments []struct{ ID string `json:"id"` } `json:"segments"`
		}
		_ = json.Unmarshal([]byte(body.Messages[1].Content), &payload)
		repairs := make([]map[string]any, 0, len(payload.Segments))
		for _, seg := range payload.Segments {
			repairs = append(repairs, map[string]any{
				"id": seg.ID, "repaired_text": "Eigenvalues satisfy A v equals lambda v.",
				"zh": "特征值满足 Av = λv。", "confidence": 0.93,
				"diffs": []map[string]string{{"from": "Igenvalues", "to": "Eigenvalues", "reason": "依据 Slide 1 术语修正"}},
			})
		}
		content, _ := json.Marshal(map[string]any{"repairs": repairs, "beyond_slides": "教授补充：特征值为 0 说明矩阵奇异。"})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   "deepseek-chat",
			"choices": []map[string]any{{"message": map[string]any{"content": string(content)}}},
			"usage":   map[string]any{"prompt_tokens": 180, "prompt_cache_hit_tokens": 0, "completion_tokens": 70},
		})
	}))
	defer dsSrv.Close()

	docWorker := &stubDocWorker{}
	api := New(Dependencies{
		Store:     store,
		Repo:      r,
		DeepSeek:  llm.NewDeepSeekClient(dsSrv.URL, r),
		DocWorker: docWorker,
		Vault:     vault,
		DataDir:   tmp,
		Token:     "tok-rev",
	})
	ts := httptest.NewServer(api.Handler())
	defer ts.Close()

	course, _ := r.CreateCourse(context.Background(), "MATH 201", "Linear Algebra", "2026 Fall")
	lec, _ := r.CreateLecture(context.Background(), course.ID, "Week 5 Eigenvalues", "live")
	segs, _ := r.InsertTranscriptSegments(context.Background(), lec.ID, []repo.TranscriptSegment{
		{StartMS: 0, EndMS: 5000, RawText: "Igenvalues satisfy A v equals lambda v."},
	})

	uploadPDF := func() (int, map[string]any) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("doc_type", "slides")
		_ = mw.WriteField("lecture_id", lec.ID)
		fw, _ := mw.CreateFormFile("file", "week5.pdf")
		_, _ = fw.Write([]byte("%PDF-1.4\n%fake-pdf-body"))
		_ = mw.Close()

		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/courses/"+course.ID+"/documents", &buf)
		req.Header.Set("Authorization", "Bearer tok-rev")
		req.Header.Set("Content-Type", mw.FormDataContentType())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("upload failed: %v", err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// First upload parses document & records Qwen Vision usage.
	code1, out1 := uploadPDF()
	if code1 != http.StatusCreated || docWorker.sawVisionHeader != "sk-qwen-secret" {
		t.Fatalf("first upload failed: code=%d header=%q out=%+v", code1, docWorker.sawVisionHeader, out1)
	}
	docMap := out1["document"].(map[string]any)
	docID := docMap["id"].(string)

	// Second upload hits SHA-256 dedup without re-invoking worker.
	code2, out2 := uploadPDF()
	if code2 != http.StatusOK || out2["deduplicated"] != true || docWorker.calls != 1 {
		t.Fatalf("expected SHA-256 deduplication, got code=%d calls=%d out=%+v", code2, docWorker.calls, out2)
	}

	// Verify Qwen usage recorded in ledger.
	usage, _ := r.GetUsageSummary(context.Background(), course.ID)
	if usage.AllTime.PromptTokens < 420 {
		t.Fatalf("expected qwen vision tokens logged, got %+v", usage.AllTime)
	}

	// Run repair pipeline.
	repReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/lectures/"+lec.ID+"/repair", bytes.NewReader([]byte(`{"document_id":"`+docID+`"}`)))
	repReq.Header.Set("Authorization", "Bearer tok-rev")
	repReq.Header.Set("Content-Type", "application/json")
	repResp, _ := http.DefaultClient.Do(repReq)
	repResp.Body.Close()
	if repResp.StatusCode != http.StatusOK {
		t.Fatalf("repair route failed: %d", repResp.StatusCode)
	}

	// Fetch unified review state.
	revReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/lectures/"+lec.ID+"/review", nil)
	revReq.Header.Set("Authorization", "Bearer tok-rev")
	revResp, _ := http.DefaultClient.Do(revReq)
	var reviewOut struct {
		SummaryMarkdown string                   `json:"summary_markdown"`
		Pages           []repo.DocumentPage      `json:"pages"`
		Segments        []repo.TranscriptSegment `json:"segments"`
	}
	_ = json.NewDecoder(revResp.Body).Decode(&reviewOut)
	revResp.Body.Close()
	if len(reviewOut.Pages) != 2 || len(reviewOut.Segments) != 1 || reviewOut.Segments[0].RepairedText == "" {
		t.Fatalf("unexpected review state: %+v", reviewOut)
	}

	// Revert segment & toggle audio_auto_delete.
	revertReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/segments/"+segs[0].ID+"/revert", nil)
	revertReq.Header.Set("Authorization", "Bearer tok-rev")
	revertResp, _ := http.DefaultClient.Do(revertReq)
	revertResp.Body.Close()
	if revertResp.StatusCode != http.StatusOK {
		t.Fatalf("revert failed: %d", revertResp.StatusCode)
	}

	patchReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/lectures/"+lec.ID+"/settings", bytes.NewReader([]byte(`{"audio_auto_delete":true}`)))
	patchReq.Header.Set("Authorization", "Bearer tok-rev")
	patchReq.Header.Set("Content-Type", "application/json")
	patchResp, _ := http.DefaultClient.Do(patchReq)
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("patch settings failed: %d", patchResp.StatusCode)
	}
}
