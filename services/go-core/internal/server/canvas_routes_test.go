package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/mcp"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestCanvasRoutesKeepLastSnapshotAndStopAfterPATRevocation(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "canvas.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	bridge := mcp.NewCanvasBridge(store, r, nil, nil)
	bridge.AllowTestHTTP = true
	api := New(Dependencies{Store: store, Repo: r, Canvas: bridge, DataDir: dir, Token: "test-secret-session-token-123456"})
	handler := api.Handler()
	send := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	var revoke atomic.Bool
	var afterRevoke atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Query().Has("cursor") {
			afterRevoke.Add(1)
		}
		if req.Header.Get("Authorization") != "Bearer canvas-pat-fixture" {
			t.Error("wrong Canvas authentication")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if req.URL.Path == "/api/v1/courses" {
			fmt.Fprint(w, `[{"id":42,"name":"Local test course"}]`)
			return
		}
		if revoke.Load() {
			revoked := send(http.MethodPost, "/api/v1/secrets/sync", `{"canvas_token":"","canvas_base_url":""}`)
			if revoked.Code != http.StatusOK {
				t.Errorf("revocation returned %d", revoked.Code)
			}
			w.Header().Add("Link", `<?cursor=second>; rel="next"`)
			fmt.Fprint(w, `[{"id":2,"name":"Partial assignment"}]`)
			return
		}
		fmt.Fprint(w, `[{"id":1,"name":"Previously published"}]`)
	}))
	defer remote.Close()
	syncTestSecrets(t, handler, fmt.Sprintf(`{"canvas_token":"canvas-pat-fixture","canvas_base_url":%q}`, remote.URL))
	sync := func() mcp.CanvasSyncReport {
		t.Helper()
		rec := send(http.MethodPost, "/api/v1/canvas/sync", `{"mode":"real"}`)
		var out mcp.CanvasSyncReport
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("Canvas sync HTTP %d: %s, %v", rec.Code, rec.Body, err)
		}
		return out
	}
	initial := sync()
	if initial.CoursesSynced != 1 || initial.AssignmentsSync != 1 {
		t.Fatalf("initial Canvas payload=%+v", initial)
	}
	revoke.Store(true)
	failed := sync()
	if failed.CoursesFailed != 1 || failed.CoursesSynced != 0 || afterRevoke.Load() != 0 {
		t.Fatalf("revocation allowed a partial update or next page: report=%+v requests=%d", failed, afterRevoke.Load())
	}
	items, err := r.ListCourseExamItems(ctx, initial.CourseIDs[0])
	if err != nil || len(items) != 1 || items[0].TopicTags[0] != "Previously published" {
		t.Fatalf("prior assignments changed: items=%+v error=%v", items, err)
	}
	rec := send(http.MethodGet, "/api/v1/canvas/status", "")
	var status mcp.CanvasStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil || rec.Code != http.StatusOK ||
		status.HasToken || status.Connected || status.BaseURL != "" || status.LastSyncSummary == nil ||
		status.LastSyncSummary.CoursesFailed != 1 || strings.Contains(rec.Body.String(), "canvas-pat-fixture") {
		t.Fatalf("stale or secret-bearing status: %s, %v", rec.Body, err)
	}
}
