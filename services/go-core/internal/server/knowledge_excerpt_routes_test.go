package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestCourseAnswersShowLateMatchingEvidenceWhenOffline(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "RAG201", "Graph algorithms", "")
	if err != nil {
		t.Fatal(err)
	}
	const explanation = "KOSARAJU identifies strongly connected components by traversing the reversed graph."
	_, pages, err := r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, DocType: "slides", Title: "Graphs.pdf", FilePath: "graphs.pdf", SHA256: "graph-algorithms",
	}, []repo.DocumentPage{{
		PageNo:  8,
		RawText: "Graph algorithms\n" + strings.Repeat("Course background text. ", 120) + "\n" + explanation,
	}})
	if err != nil {
		t.Fatal(err)
	}
	handler := New(Dependencies{Store: store, Repo: r, DataDir: dir, Token: "knowledge-test"}).Handler()
	for _, route := range []string{"/qa", "/agent/ask"} {
		t.Run(route, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/courses/"+course.ID+route,
				strings.NewReader(`{"question":"请解释 Kosaraju 怎么识别图中的组件？"}`))
			req.Header.Set("Authorization", "Bearer knowledge-test")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, req)
			var result struct {
				AnswerZh    string              `json:"answer_zh"`
				Citations   []repo.KnowledgeHit `json:"citations"`
				GeneratedAI bool                `json:"generated_ai"`
			}
			if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil {
				t.Fatalf("unexpected response %d: %s", response.Code, response.Body)
			}
			if result.GeneratedAI || !strings.Contains(result.AnswerZh, explanation) || len(result.Citations) != 1 ||
				result.Citations[0].SourceID != pages[0].ID || !strings.Contains(result.Citations[0].Snippet, explanation) {
				t.Fatalf("answer lost the matched evidence: %+v", result)
			}
		})
	}
}
