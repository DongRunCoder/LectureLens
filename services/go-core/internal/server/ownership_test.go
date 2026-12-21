package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/exam"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestCourseOwnershipRejectsMismatchedResourcesBeforeWriting(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "ownership.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	api := New(Dependencies{Store: store, Repo: r, Token: "tok-ownership", DataDir: tmp})
	call := func(t *testing.T, path string, body any, want int) *httptest.ResponseRecorder {
		t.Helper()
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer tok-ownership")
		req.Header.Set("Content-Type", "application/json")
		result := httptest.NewRecorder()
		api.Handler().ServeHTTP(result, req)
		if result.Code != want {
			t.Fatalf("POST %s: status %d, want %d, body %s", path, result.Code, want, result.Body)
		}
		return result
	}

	a, err := r.CreateCourse(ctx, "A", "First course", "Fall")
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.CreateCourse(ctx, "B", "Second course", "Fall")
	if err != nil {
		t.Fatal(err)
	}
	lecture, err := r.CreateLecture(ctx, b.ID, "Second course lecture", "live")
	if err != nil {
		t.Fatal(err)
	}
	doc, _, err := r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: b.ID, LectureID: lecture.ID, DocType: "slides", Title: "B slide", SHA256: "fixture-B",
	}, []repo.DocumentPage{{PageNo: 1, RawText: "Spectral radius bounds", Keywords: []string{"Spectral radius"}}})
	if err != nil {
		t.Fatal(err)
	}
	seed, err := r.ReplaceDocumentExamItems(ctx, b.ID, doc.ID, []repo.ExamItem{
		{QuestionNo: "Q1", TopicTags: []string{"Spectral radius"}, QuestionType: "proof", WeightScore: 2},
	})
	if err != nil || len(seed) != 1 {
		t.Fatalf("seed B exam items = %v, %v", seed, err)
	}
	aPath, bPath := "/api/v1/courses/"+a.ID, "/api/v1/courses/"+b.ID
	mockResponse := call(t, bPath+"/exam/mock", map[string]any{"mode": "weakness_sprint", "question_count": 2}, http.StatusCreated)
	var mockView exam.MockExamView
	if err := json.Unmarshal(mockResponse.Body.Bytes(), &mockView); err != nil || len(mockView.Questions) == 0 {
		t.Fatalf("decode mock: %v, %s", err, mockResponse.Body)
	}
	qID := mockView.Questions[0].ID
	mockPath := "/api/v1/mock-exams/" + mockView.ID
	sessionResponse := call(t, bPath+"/tutor/sessions", map[string]string{"topic": "Spectral radius", "lecture_id": lecture.ID}, http.StatusCreated)
	var session agent.TutorSession
	if err := json.Unmarshal(sessionResponse.Body.Bytes(), &session); err != nil || session.ID == "" {
		t.Fatalf("decode tutor session: %v, %s", err, sessionResponse.Body)
	}
	sessionPath := "/api/v1/tutor/sessions/" + session.ID
	for _, tc := range []struct {
		name, path string
		body       any
	}{
		{"preclass document", aPath + "/preclass-prep", map[string]string{"document_id": doc.ID}},
		{"exam extraction document", aPath + "/exam/extract/" + doc.ID, nil},
		{"email lecture", aPath + "/email-draft", map[string]string{"lecture_id": lecture.ID}},
		{"tutor lecture", aPath + "/tutor/sessions", map[string]string{"topic": "Spectral radius", "lecture_id": lecture.ID}},
		{"exam attempt course", mockPath + "/submit", map[string]string{"course_id": a.ID, "question_id": qID, "grading_mode": "self", "outcome": "wrong"}},
		{"exam variant course", mockPath + "/variant", map[string]string{"course_id": a.ID, "question_id": qID}},
		{"exam question", mockPath + "/submit", map[string]string{"course_id": b.ID, "question_id": "not-in-this-exam", "grading_mode": "self", "outcome": "wrong"}},
		{"tutor turn course", sessionPath + "/messages", map[string]string{"course_id": a.ID, "message": "Different course"}},
		{"tutor completion course", sessionPath + "/complete", map[string]string{"course_id": a.ID, "outcome": "understood", "note": "Different course"}},
	} {
		t.Run(tc.name, func(t *testing.T) { call(t, tc.path, tc.body, http.StatusNotFound) })
	}
	_, _, err = r.RecordPracticeAttemptAndEvolve(ctx, repo.PracticeAttempt{
		CourseID: a.ID, MockExamID: mockView.ID, QuestionID: qID, TopicTags: []string{"Spectral radius"}, Outcome: "mastered",
	})
	if !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("cross-course attempt at repository layer: %v", err)
	}
	for _, table := range []string{"practice_attempts", "topic_mastery", "glossary_terms", "tutor_messages"} {
		var rows int
		if err := store.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&rows); err != nil || rows != 0 {
			t.Fatalf("mismatched requests wrote into %s: count=%d err=%v", table, rows, err)
		}
	}
	var persistedItem string
	if err := store.DB().QueryRow(`SELECT id FROM exam_items WHERE document_id = ? AND course_id = ?`, doc.ID, b.ID).Scan(&persistedItem); err != nil || persistedItem != seed[0].ID {
		t.Fatalf("foreign extraction touched B's existing item: %q, %v", persistedItem, err)
	}
	call(t, mockPath+"/submit", map[string]string{"course_id": b.ID, "question_id": qID, "grading_mode": "self", "outcome": "wrong"}, http.StatusOK)
	call(t, sessionPath+"/messages", map[string]string{"course_id": b.ID, "message": "Can we derive the bound?"}, http.StatusOK)
	call(t, bPath+"/preclass-prep", map[string]string{"document_id": doc.ID}, http.StatusOK)
	for _, table := range []string{"practice_attempts", "topic_mastery", "glossary_terms"} {
		var owner string
		if err := store.DB().QueryRowContext(ctx, "SELECT course_id FROM "+table).Scan(&owner); err != nil || owner != b.ID {
			t.Fatalf("correctly scoped request did not write to B in %s: owner=%q err=%v", table, owner, err)
		}
	}

	// Old databases could contain rows whose independent foreign keys were both
	// valid even though their course IDs disagreed. Keep them out of the active view.
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO exam_items (id, course_id, document_id, question_no)
		VALUES ('legacy-item', ?, ?, 'Q2')`, a.ID, doc.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO practice_attempts
		(id, course_id, mock_exam_id, question_id, grading_mode, outcome, created_at) VALUES ('legacy-attempt', ?, ?, ?, 'self', 'wrong', 'old')`,
		a.ID, mockView.ID, qID); err != nil {
		t.Fatal(err)
	}
	if items, err := r.ListCourseExamItems(ctx, a.ID); err != nil || len(items) != 0 {
		t.Fatalf("foreign document appeared in A's dashboard: %+v, %v", items, err)
	}
	if attempts, err := r.ListPracticeAttempts(ctx, mockView.ID); err != nil || len(attempts) != 1 || attempts[0].CourseID != b.ID {
		t.Fatalf("foreign attempt appeared in B's exam: %+v, %v", attempts, err)
	}
}
