package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/memory"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func tutorBoundaryFixture(t *testing.T) (*db.Store, *repo.Repository, func(string, string, string) *httptest.ResponseRecorder) {
	t.Helper()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "tutor-boundaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	r := repo.New(store)
	api := New(Dependencies{Store: store, Repo: r, Token: "tutor-boundary-test", DataDir: dir}).Handler()
	return store, r, func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer tutor-boundary-test")
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		return rec
	}
}

func TestCourseMemoryRejectsStaleScopeAndPaginates(t *testing.T) {
	ctx := context.Background()
	store, r, request := tutorBoundaryFixture(t)
	course, err := r.CreateCourse(ctx, "MEM101", "Memory fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := r.CreateCourse(ctx, "MEM102", "Other course", "")
	if err != nil {
		t.Fatal(err)
	}
	path := "/courses/" + course.ID + "/memory"
	const global = "{\"category\":\"preference\",\"content\":\"Prefer diagrams\",\"global\":true}"
	for i := 0; i < 23; i++ {
		rec := request(http.MethodPost, path, fmt.Sprintf("{\"category\":\"preference\",\"content\":\"Item %d\"}", i))
		if rec.Code != http.StatusCreated {
			t.Fatal(rec.Code, rec.Body)
		}
	}
	if rec := request(http.MethodPost, path, global); rec.Code != http.StatusCreated {
		t.Fatal(rec.Code, rec.Body)
	}
	if rec := request(http.MethodPost, "/courses/"+other.ID+"/memory", "{\"content\":\"Another course\"}"); rec.Code != http.StatusCreated {
		t.Fatal(rec.Code, rec.Body)
	}
	type memoryPage struct {
		Memories   []memory.MemoryItem `json:"memories"`
		NextOffset int                 `json:"next_offset"`
	}
	var first, second memoryPage
	for i, page := range []*memoryPage{&first, &second} {
		rec := request(http.MethodGet, fmt.Sprintf("%s?offset=%d", path, i*20), "")
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), page) != nil {
			t.Fatal(rec.Code, rec.Body)
		}
	}
	seen := map[string]bool{}
	for _, item := range append(first.Memories, second.Memories...) {
		if seen[item.ID] || (item.CourseID != "" && item.CourseID != course.ID) {
			t.Fatalf("duplicate or wrong course memory %+v", item)
		}
		seen[item.ID] = true
	}
	if len(first.Memories) != 20 || first.NextOffset != 20 || len(second.Memories) != 4 || second.NextOffset != 0 {
		t.Fatalf("unexpected pagination %+v, %+v", first, second)
	}
	if rec := request(http.MethodDelete, "/courses/"+course.ID, ""); rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body)
	}
	for _, tc := range []struct{ method, body string }{
		{http.MethodGet, ""},
		{http.MethodPost, "{\"content\":\"stale course\"}"},
		{http.MethodPost, global},
	} {
		if rec := request(tc.method, path, tc.body); rec.Code != http.StatusNotFound {
			t.Fatalf("%s stale course: HTTP %d %s", tc.method, rec.Code, rec.Body)
		}
		if rec := request(tc.method, "/courses/%20/memory", tc.body); rec.Code != http.StatusNotFound {
			t.Fatalf("%s blank course: HTTP %d %s", tc.method, rec.Code, rec.Body)
		}
	}
	var orphaned, globalEvidence int
	if err := store.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM user_memory_items WHERE course_id=?", course.ID).Scan(&orphaned); err != nil {
		t.Fatal(err)
	}
	if err := store.DB().QueryRowContext(ctx, "SELECT evidence_count FROM user_memory_items WHERE course_id=''").Scan(&globalEvidence); err != nil {
		t.Fatal(err)
	}
	if orphaned != 0 || globalEvidence != 1 {
		t.Fatalf("stale writes changed memory: orphaned=%d global evidence=%d", orphaned, globalEvidence)
	}
}

func TestTutorRejectsOversizedTopicAndUnknownOutcome(t *testing.T) {
	ctx := context.Background()
	store, r, request := tutorBoundaryFixture(t)
	course, err := r.CreateCourse(ctx, "TUT101", "Tutor fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	sessions := "/courses/" + course.ID + "/tutor/sessions"
	t.Run("topic", func(t *testing.T) {
		if rec := request(http.MethodPost, sessions, fmt.Sprintf("{\"topic\":%q}", strings.Repeat("题", 121))); rec.Code != http.StatusBadRequest {
			t.Fatalf("overlong topic accepted: %d, %s", rec.Code, rec.Body)
		}
	})
	t.Run("outcome", func(t *testing.T) {
		reply := request(http.MethodPost, sessions, fmt.Sprintf("{\"topic\":%q}", strings.Repeat("题", 120)))
		var session agent.TutorSession
		if reply.Code != http.StatusCreated || json.Unmarshal(reply.Body.Bytes(), &session) != nil {
			t.Fatal(reply.Code, reply.Body)
		}
		path := "/tutor/sessions/" + session.ID
		if rec := request(http.MethodPost, path+"/messages", "{\"message\":\"Here is my reasoning.\"}"); rec.Code != http.StatusOK {
			t.Fatal(rec.Code, rec.Body)
		}
		if rec := request(http.MethodPost, path+"/complete", "{\"outcome\":\"understanded\"}"); rec.Code != http.StatusBadRequest {
			t.Fatalf("unknown outcome accepted: %d, %s", rec.Code, rec.Body)
		}
		if rec := request(http.MethodPost, path+"/complete", "{\"outcome\":\"partial\"}"); rec.Code != http.StatusOK {
			t.Fatal(rec.Code, rec.Body)
		}
		rows, err := r.ListTopicMastery(ctx, course.ID)
		if err != nil || len(rows) != 0 {
			t.Fatalf("unexpected mastery %+v, %v", rows, err)
		}
	})
	t.Run("legacy oversized topic", func(t *testing.T) {
		var session agent.TutorSession
		rec := request(http.MethodPost, sessions, "{\"topic\":\"Old calculus session\"}")
		if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &session) != nil {
			t.Fatal(rec.Code, rec.Body)
		}
		oldTopic := strings.Repeat("旧", 121)
		if _, err := store.DB().ExecContext(ctx, "UPDATE tutor_sessions SET topic = ? WHERE id = ?", oldTopic, session.ID); err != nil {
			t.Fatal(err)
		}
		path := "/tutor/sessions/" + session.ID
		if rec := request(http.MethodPost, path+"/messages", "{\"message\":\"Here is my earlier reasoning.\"}"); rec.Code != http.StatusOK {
			t.Fatal(rec.Code, rec.Body)
		}
		rec = request(http.MethodPost, path+"/complete", "{\"outcome\":\"partial\"}")
		var completion agent.CompleteSessionResult
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &completion) != nil ||
			completion.Session.Topic != oldTopic || completion.Session.SelfAssessment != "partial" || completion.EvolvedTopic != nil {
			t.Fatalf("legacy topic failed settlement or changed identity: %d, %s", rec.Code, rec.Body)
		}
	})
}
