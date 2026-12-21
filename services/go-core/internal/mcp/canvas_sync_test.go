package mcp

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestCanvasPaginatedSnapshotsUpdateSearchAndDeadlines(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "canvas.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	r := repo.New(store)
	bridge := NewCanvasBridge(store, r, nil, nil)
	bridge.AllowTestHTTP = true
	var step atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.Header.Get("Authorization") != "Bearer canvas-fixture" {
			t.Errorf("expected authenticated read-only request, got %s %s", req.Method, req.URL.Path)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch req.URL.Path {
		case "/api/v1/courses":
			if req.URL.Query().Get("cursor") == "course,second" {
				fmt.Fprint(w, `[{"id":"902","course_code":"B","name":"Second course"}]`)
				return
			}
			w.Header().Add("Link", fmt.Sprintf(`<http://%s/api/v1/courses?cursor=course,second>; rel="next"`, req.Host))
			fmt.Fprint(w, `[{"id":9007199254740993,"course_code":"A","name":"First course"}]`)
		case "/api/v1/courses/9007199254740993/assignments":
			switch step.Load() {
			case 0:
				if req.URL.Query().Get("cursor") == "assignment,second" {
					fmt.Fprint(w, `[{"id":2,"name":"RemovedTopic","description":"<p>Original second sheet</p>"}]`)
					return
				}
				w.Header().Add("Link", fmt.Sprintf(`<http://%s/api/v1/courses/9007199254740993/assignments?cursor=assignment,second>; rel="next"`, req.Host))
				fmt.Fprint(w, `[{"id":1,"name":"Analysis","due_at":"2030-03-10T23:00:00Z","description":"<p>OldSheet</p>"}]`)
			case 1:
				fmt.Fprint(w, `[{"id":1,"name":"Analysis","due_at":"2030-03-27T23:00:00Z","description":"<p>UpdatedSheet</p>"}]`)
			case 2:
				if req.URL.Query().Has("cursor") {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				w.Header().Add("Link", `<?cursor=broken>; rel="next"`)
				fmt.Fprint(w, `[{"id":3,"name":"UncommittedSheet"}]`)
			default:
				fmt.Fprint(w, `[]`)
			}
		case "/api/v1/courses/902/assignments":
			fmt.Fprint(w, `[{"id":1,"name":"SecondCourseSheet"}]`)
		default:
			t.Errorf("unexpected path %s", req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(remote.Close)
	sync := func() CanvasSyncReport {
		t.Helper()
		report, err := bridge.Sync(ctx, "real", remote.URL, "canvas-fixture")
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	first := sync()
	if first.CoursesSynced != 2 || first.AssignmentsSync != 3 {
		t.Fatalf("paginated courses and assignments = %+v", first)
	}
	firstCourse, secondCourse := first.CourseIDs[0], first.CourseIDs[1]
	docs, err := r.ListDocuments(ctx, firstCourse, "", "homework")
	if err != nil || len(docs) != 1 || docs[0].PageCount != 2 {
		t.Fatalf("initial homework docs %+v, %v", docs, err)
	}
	docID := docs[0].ID
	// Older installs have the generated homework URL but no origin column value.
	if _, err := store.DB().ExecContext(ctx, `UPDATE courses SET canvas_origin = '' WHERE id = ?`, firstCourse); err != nil {
		t.Fatal(err)
	}
	step.Store(1)
	update := sync()
	if update.AssignmentsSync != 2 || update.CourseIDs[0] != firstCourse {
		t.Fatalf("updated report = %+v", update)
	}
	type snapshot struct{ pageText, sourceRef string }
	readFirst := func() snapshot {
		t.Helper()
		pages, err := r.ListDocumentPages(ctx, docID)
		if err != nil || len(pages) != 1 {
			t.Fatalf("updated homework pages %+v, %v", pages, err)
		}
		items, err := r.ListCourseExamItems(ctx, firstCourse)
		if err != nil || len(items) != 1 || items[0].DocumentID != docID {
			t.Fatalf("updated homework exam items %+v, %v", items, err)
		}
		return snapshot{pages[0].RawText, items[0].SourceRef}
	}
	fs := readFirst()
	if !strings.Contains(fs.pageText, "UpdatedSheet") || !strings.Contains(fs.pageText, "2030-03-27") || !strings.Contains(fs.sourceRef, "2030-03-27") {
		t.Fatalf("updated description/deadline failed: %+v", fs)
	}
	assertHits := func(match string, want int) {
		t.Helper()
		var count int
		err := store.DB().QueryRowContext(ctx, `SELECT count(*) FROM document_pages_fts WHERE document_pages_fts MATCH ? AND document_id = ?`, match, docID).Scan(&count)
		if err != nil || count != want {
			t.Fatalf("FTS term %s = %d, %v, want %d", match, count, err, want)
		}
	}
	assertHits("UpdatedSheet", 1)
	assertHits("OldSheet", 0)
	assertHits("RemovedTopic", 0)
	step.Store(2)
	partial := sync()
	if partial.CoursesFailed != 1 || partial.CoursesSynced != 1 || partial.AssignmentsSync != 1 || partial.CourseIDs[0] != secondCourse || readFirst() != fs {
		t.Fatalf("failed subsequent page must keep the previous complete snapshot: %+v", partial)
	}
	assertHits("UncommittedSheet", 0)
	step.Store(3)
	if empty := sync(); empty.CoursesSynced != 2 || empty.AssignmentsSync != 1 {
		t.Fatalf("empty assignment list report = %+v", empty)
	}
	assertHits("UpdatedSheet", 0)
	items, err := r.ListCourseExamItems(ctx, firstCourse)
	if err != nil || len(items) != 0 {
		t.Fatalf("cleared homework exam items %+v, %v", items, err)
	}
	items, err = r.ListCourseExamItems(ctx, secondCourse)
	if err != nil || len(items) != 1 || items[0].TopicTags[0] != "SecondCourseSheet" {
		t.Fatalf("other course assignment data changed %+v, %v", items, err)
	}

	otherSchool := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/api/v1/courses" {
			fmt.Fprint(w, `[{"id":902,"name":"Another school's course"}]`)
			return
		}
		fmt.Fprint(w, `[{"id":1,"name":"AnotherSchoolSheet"}]`)
	}))
	t.Cleanup(otherSchool.Close)
	other, err := bridge.Sync(ctx, "real", otherSchool.URL, "canvas-fixture")
	if err != nil || other.CoursesSynced != 1 || other.CourseIDs[0] == secondCourse {
		t.Fatalf("courses with identical remote IDs were not isolated: %+v, %v", other, err)
	}
	items, err = r.ListCourseExamItems(ctx, secondCourse)
	if err != nil || len(items) != 1 || items[0].TopicTags[0] != "SecondCourseSheet" {
		t.Fatalf("other school changed prior assignments %+v, %v", items, err)
	}
}

func TestCanvasPaginationAndRedirectStayOnConfiguredOrigin(t *testing.T) {
	var calls atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `[]`)
	}))
	t.Cleanup(other.Close)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.URL.Query().Has("loop"):
			w.Header().Set("Link", `<?loop>; rel="next"`)
		case req.URL.Query().Has("redirect"):
			http.Redirect(w, req, other.URL+"/api/v1/courses", http.StatusTemporaryRedirect)
			return
		default:
			w.Header().Set("Link", fmt.Sprintf(`<%s/api/v1/courses>; rel="next"`, other.URL))
		}
		fmt.Fprint(w, `[]`)
	}))
	t.Cleanup(remote.Close)
	bridge := NewCanvasBridge(nil, nil, nil, nil)
	bridge.AllowTestHTTP = true
	origin, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	session := bridge.newCanvasSession(origin, "fixture", nil)
	for _, query := range []string{"", "?redirect", "?loop"} {
		if _, err := fetchCanvasPages[canvasCourse](context.Background(), session, remote.URL+"/api/v1/courses"+query); err == nil {
			t.Fatalf("invalid follow-up %q succeeded", query)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("unexpected requests left configured Canvas: %d", calls.Load())
	}
}
