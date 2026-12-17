package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/exam"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func TestExamRoutesAdaptiveMasteryOverrideAndVariant(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "exam_routes.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	r := repo.New(store)
	api := New(Dependencies{
		Store: store,
		Repo:  r,
		Vault: secrets.NewVault(),
		Token: "tok-exam",
	})
	ts := httptest.NewServer(api.Handler())
	defer ts.Close()

	doJSON := func(method, path string, body any) *http.Response {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req, _ := http.NewRequest(method, ts.URL+path, &buf)
		req.Header.Set("Authorization", "Bearer tok-exam")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		return resp
	}

	course, _ := r.CreateCourse(context.Background(), "STAT 110", "Probability", "2026 Fall")
	doc, _, _ := r.CreateDocumentWithPages(context.Background(), repo.Document{
		CourseID: course.ID, DocType: "past_exam", Title: "Final2025.pdf", YearTerm: "2025 Fall", FilePath: "f.pdf", SHA256: "h1",
	}, []repo.DocumentPage{{PageNo: 1, RawText: "Problem 1: Bayes Theorem\nProblem 2: Markov Chains"}})
	_, _ = r.ReplaceDocumentExamItems(context.Background(), course.ID, doc.ID, []repo.ExamItem{
		{QuestionNo: "Q1", TopicTags: []string{"Bayes Theorem"}, QuestionType: "calculation", WeightScore: 2, ExtractedStem: "Compute posterior probability", SourceRef: "2025 Final · Q1"},
		{QuestionNo: "Q2", TopicTags: []string{"Markov Chains"}, QuestionType: "proof", WeightScore: 2, ExtractedStem: "Find stationary distribution", SourceRef: "2025 Final · Q2"},
	})

	// 1. Manual override: mark Bayes Theorem as mastered.
	ovResp := doJSON(http.MethodPatch, "/api/v1/courses/"+course.ID+"/mastery", map[string]string{
		"topic": "Bayes Theorem", "action": "force_mastered",
	})
	ovResp.Body.Close()
	if ovResp.StatusCode != http.StatusOK {
		t.Fatalf("mastery override failed: %d", ovResp.StatusCode)
	}

	// 2. Generate weakness_sprint mock exam -> skips Bayes Theorem!
	mResp := doJSON(http.MethodPost, "/api/v1/courses/"+course.ID+"/exam/mock", map[string]any{
		"mode": "weakness_sprint", "question_count": 2,
	})
	var mockView exam.MockExamView
	_ = json.NewDecoder(mResp.Body).Decode(&mockView)
	mResp.Body.Close()
	if mResp.StatusCode != http.StatusCreated || len(mockView.SkippedMasteredTopics) != 1 || mockView.SkippedMasteredTopics[0] != "Bayes Theorem" {
		t.Fatalf("expected Bayes Theorem skipped, got status=%d view=%+v", mResp.StatusCode, mockView)
	}

	// 3. Submit wrong feedback on Markov Chains -> evolves mastery & generates variant drill!
	subResp := doJSON(http.MethodPost, "/api/v1/mock-exams/"+mockView.ID+"/submit", map[string]any{
		"question_id":   mockView.Questions[0].ID,
		"grading_mode":  "self",
		"outcome":       "wrong",
		"error_pattern": "忘记平稳分布概率和为 1 约束",
	})
	subResp.Body.Close()
	if subResp.StatusCode != http.StatusOK {
		t.Fatalf("submit failed: %d", subResp.StatusCode)
	}

	varResp := doJSON(http.MethodPost, "/api/v1/mock-exams/"+mockView.ID+"/variant", map[string]any{
		"question_id":   mockView.Questions[0].ID,
		"error_pattern": "忘记平稳分布概率和为 1 约束",
	})
	var varOut struct {
		Question exam.MockQuestion `json:"question"`
	}
	_ = json.NewDecoder(varResp.Body).Decode(&varOut)
	varResp.Body.Close()
	if varResp.StatusCode != http.StatusOK || varOut.Question.ID == "" {
		t.Fatalf("variant failed: status=%d out=%+v", varResp.StatusCode, varOut)
	}

	// 4. Dashboard returns full state.
	dashResp := doJSON(http.MethodGet, "/api/v1/courses/"+course.ID+"/exam/dashboard", nil)
	dashResp.Body.Close()
	if dashResp.StatusCode != http.StatusOK {
		t.Fatalf("dashboard failed: %d", dashResp.StatusCode)
	}
}
