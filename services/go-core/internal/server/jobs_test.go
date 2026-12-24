package server

import (
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestJobAPIControlsOnlyPersistedTasks(t *testing.T) {
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	const token = "test-secret-session-token-123456"
	srv := New(Dependencies{Store: store, Repo: r, Token: token, DataDir: t.TempDir()})
	j, err := r.EnqueueJob(t.Context(), repo.JobSpec{Type: "fixture", Target: "test", Revision: "1", Parameters: "{\"private\":true}"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		method, path string
		code         int
	}{{"GET", "", 200}, {"POST", "/pause", 200}, {"POST", "/resume", 200}, {"POST", "/cancel", 200}, {"POST", "/resume", 409}} {
		req := httptest.NewRequest(tt.method, "/api/v1/jobs/"+j.ID+tt.path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		if w.Code != tt.code || strings.Contains(w.Body.String(), "private") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
