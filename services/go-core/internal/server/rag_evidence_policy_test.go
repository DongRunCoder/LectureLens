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

func TestCourseAnswersDoNotUsePastExamOptionsAsTeachingEvidence(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "rag-policy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "EVIDENCE", "Evidence policy fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ docType, title, body string }{
		{"slides", "Week [1].pdf", "Kinetic coefficient is 0.4."},
		{"slides", "Week ［1］.pdf", "Kinetic coefficient defines the relation between friction and normal force."},
		{"past_exam", "Past test.pdf", "Kinetic coefficient question. Option B: the value is 0.9."},
		{"homework", "Homework.pdf", "Compute the kinetic coefficient. Try the guess 1.9."},
	} {
		if _, _, err := r.CreateDocumentWithPages(ctx, repo.Document{CourseID: course.ID, DocType: item.docType, Title: item.title,
			FilePath: item.title, SHA256: item.title}, []repo.DocumentPage{{PageNo: 1, RawText: item.body}}); err != nil {
			t.Fatal(err)
		}
	}
	h := New(Dependencies{Store: store, Repo: r, DataDir: dir, Token: "rag-policy-test"}).Handler()
	type hit struct {
		DocType  string `json:"doc_type"`
		Citation string `json:"citation"`
		Snippet  string `json:"snippet"`
	}
	for _, path := range []string{"/qa", "/agent/ask", "/rag/search"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/courses/"+course.ID+path,
				strings.NewReader(`{"question":"kinetic coefficient","query":"kinetic coefficient"}`))
			req.Header.Set("Authorization", "Bearer rag-policy-test")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			var result struct {
				Answer    string `json:"answer_zh"`
				Citations []hit  `json:"citations"`
				Hits      []hit  `json:"hits"`
			}
			if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil {
				t.Fatalf("unexpected response %d: %s", rec.Code, rec.Body)
			}
			if path == "/rag/search" {
				types := make(map[string]string)
				for _, page := range result.Hits {
					types[page.DocType] = page.Citation
				}
				if len(result.Hits) != 4 || !strings.HasPrefix(types["past_exam"], "[Past Exam ") ||
					!strings.HasPrefix(types["homework"], "[Homework ") {
					t.Fatalf("catalog lost or misclassified assessment materials: %+v", result.Hits)
				}
				return
			}
			if len(result.Citations) != 2 || result.Citations[0].Citation == result.Citations[1].Citation ||
				!strings.Contains(result.Answer, "0.4") || strings.Contains(result.Answer, "0.9") || strings.Contains(result.Answer, "1.9") {
				t.Fatalf("ambiguous or unsuitable teaching evidence: %+v", result)
			}
		})
	}
}
