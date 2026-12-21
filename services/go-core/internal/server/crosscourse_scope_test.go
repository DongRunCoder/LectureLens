package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/crosscourse"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestCrossCourseAnalysisScopeAndMCPRead(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store, err := db.Open(filepath.Join(root, "roi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	graph := rag.NewEngine(store, r, nil)
	courseIDs := make([]string, 0, 3)
	for i, name := range []string{"Eigenvalues", "Hessian Matrix", "Covariance Matrix"} {
		course, err := r.CreateCourse(ctx, fmt.Sprintf("ROI %d", i+1), name, "")
		if err != nil {
			t.Fatal(err)
		}
		courseIDs = append(courseIDs, course.ID)
		if err := graph.UpsertConceptEdge(ctx, course.ID, name, "Fixture application", "prerequisite", "", 0.9); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.UpdateTopicManualOverride(ctx, courseIDs[0], "Eigenvalues", "force_mastered"); err != nil {
		t.Fatal(err)
	}
	api := New(Dependencies{Store: store, Repo: r, RAG: graph, Token: "scope-fixture", DataDir: root})
	call := func(t *testing.T, method, path, body string, status int, target any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer scope-fixture")
		res := httptest.NewRecorder()
		api.Handler().ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, res.Code, status, res.Body)
		}
		if target != nil {
			if err := json.Unmarshal(res.Body.Bytes(), target); err != nil {
				t.Fatal(err)
			}
		}
	}
	const analyze = "/api/v1/cross-course/analyze"
	const list = "/api/v1/cross-course/clusters"
	const mcpRequest = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_cross_course_high_roi_topics","arguments":{"limit":1}}}`
	readMCP := func(t *testing.T) crosscourse.AnalyzeReport {
		t.Helper()
		var rpc struct {
			Result struct {
				IsError bool                `json:"isError"`
				Content []map[string]string `json:"content"`
			} `json:"result"`
		}
		call(t, http.MethodPost, "/mcp", mcpRequest, http.StatusOK, &rpc)
		if rpc.Result.IsError || len(rpc.Result.Content) != 1 {
			t.Fatalf("MCP response: %+v", rpc)
		}
		var response crosscourse.AnalyzeReport
		if err := json.Unmarshal([]byte(rpc.Result.Content[0]["text"]), &response); err != nil {
			t.Fatal(err)
		}
		return response
	}

	t.Run("cold MCP lookup returns an offline result without publication", func(t *testing.T) {
		if got := readMCP(t); got.Persisted || len(got.Clusters) != 1 || got.Clusters[0].CourseCount != 3 {
			t.Fatalf("unexpected cold-cache MCP results: %+v", got)
		}
		var cached crosscourse.AnalyzeReport
		call(t, http.MethodGet, list, "", http.StatusOK, &cached)
		if len(cached.Clusters) != 0 {
			t.Fatalf("MCP read published clusters: %+v", cached.Clusters)
		}
	})

	var global crosscourse.AnalyzeReport
	call(t, http.MethodPost, analyze, "{}", http.StatusOK, &global)
	if !global.Persisted || len(global.Clusters) == 0 || global.Clusters[0].CourseCount != 3 || global.ScannedCourses != 3 {
		t.Fatalf("expected complete global scan: %+v", global)
	}
	var published crosscourse.AnalyzeReport
	call(t, http.MethodGet, list, "", http.StatusOK, &published)
	if len(published.Clusters) == 0 {
		t.Fatal("global scan did not publish a snapshot")
	}
	currentID := published.Clusters[0].ID
	for _, count := range []int{2, 1} {
		t.Run(fmt.Sprintf("scope of %d courses preserves global snapshot", count), func(t *testing.T) {
			filter, err := json.Marshal(map[string]any{"course_ids": courseIDs[:count]})
			if err != nil {
				t.Fatal(err)
			}
			var preview crosscourse.AnalyzeReport
			call(t, http.MethodPost, analyze, string(filter), http.StatusOK, &preview)
			if preview.Persisted || preview.ScannedCourses != count ||
				(count == 2 && (len(preview.Clusters) == 0 || preview.Clusters[0].CourseCount != count)) ||
				(count == 1 && len(preview.Clusters) != 0) {
				t.Fatalf("unexpected scoped report: %+v", preview)
			}
			var current crosscourse.AnalyzeReport
			call(t, http.MethodGet, list, "", http.StatusOK, &current)
			if !reflect.DeepEqual(current.Clusters, published.Clusters) {
				t.Fatalf("filtered scan replaced complete global results: %+v", current.Clusters)
			}
		})
	}
	t.Run("invalid selection cannot publish", func(t *testing.T) {
		for _, payload := range []string{`{"course_ids":[" " ]}`, `{"course_ids":1}`, `{}{}`, `{"course_ids":[`} {
			call(t, http.MethodPost, analyze, payload, http.StatusBadRequest, nil)
		}
		call(t, http.MethodPost, analyze, `{"course_ids":["missing-course"]}`, http.StatusNotFound, nil)
		var current crosscourse.AnalyzeReport
		call(t, http.MethodGet, list, "", http.StatusOK, &current)
		if !reflect.DeepEqual(current.Clusters, published.Clusters) {
			t.Fatalf("invalid selection replaced complete global results: %+v", current.Clusters)
		}
	})
	t.Run("failed scan keeps the last complete snapshot", func(t *testing.T) {
		if _, err := store.DB().Exec(`ALTER TABLE concept_edges RENAME TO fixture_unavailable_edges`); err != nil {
			t.Fatal(err)
		}
		call(t, http.MethodPost, analyze, "{}", http.StatusInternalServerError, nil)
		if _, err := store.DB().Exec(`ALTER TABLE fixture_unavailable_edges RENAME TO concept_edges`); err != nil {
			t.Fatal(err)
		}
		var current crosscourse.AnalyzeReport
		call(t, http.MethodGet, list, "", http.StatusOK, &current)
		if !reflect.DeepEqual(current.Clusters, published.Clusters) {
			t.Fatalf("failed analysis replaced complete global results: %+v", current.Clusters)
		}
	})
	t.Run("published cluster remains available to the study bridge", func(t *testing.T) {
		got := readMCP(t)
		if !got.Persisted || len(got.Clusters) != 1 || got.Clusters[0].ID != currentID || got.Clusters[0].CourseCount != 3 {
			t.Fatalf("unexpected warm-cache MCP results: %+v", got)
		}
		call(t, http.MethodPost, list+"/"+currentID+"/study-bridge",
			fmt.Sprintf(`{"action":"soft_sync","primary_course_id":%q}`, courseIDs[0]), http.StatusOK, nil)
		for query, want := range map[string]int{
			"SELECT COUNT(*) FROM cross_course_transfer_hints":     2,
			"SELECT COUNT(*) FROM practice_attempts":               0,
			"SELECT COALESCE(sum(attempts), 0) FROM topic_mastery": 0,
		} {
			var count int
			if err := store.DB().QueryRow(query).Scan(&count); err != nil || count != want {
				t.Fatalf("%s = %d, want %d, err: %v", query, count, want, err)
			}
		}
	})
	t.Run("concurrent global and filtered scans publish only global results", func(t *testing.T) {
		start := make(chan struct{})
		globalDone := make(chan string, 1)
		errs := make(chan error, 3)
		go func() {
			<-start
			var latest crosscourse.AnalyzeReport
			for range 8 {
				report, err := api.deps.CrossCourse.Analyze(ctx, crosscourse.AnalyzeOptions{})
				if err != nil {
					errs <- err
					return
				}
				if !report.Persisted || len(report.Clusters) == 0 || report.Clusters[0].CourseCount != 3 {
					errs <- fmt.Errorf("global scan returned incomplete report: %+v", report)
					return
				}
				latest = report
			}
			globalDone <- latest.Clusters[0].ID
			errs <- nil
		}()
		go func() {
			<-start
			for range 12 {
				report, err := api.deps.CrossCourse.Analyze(ctx, crosscourse.AnalyzeOptions{CourseIDs: courseIDs[:2]})
				if err != nil {
					errs <- err
					return
				}
				if report.Persisted || len(report.Clusters) == 0 || report.Clusters[0].CourseCount != 2 {
					errs <- fmt.Errorf("filtered scan returned the wrong scope: %+v", report)
					return
				}
			}
			errs <- nil
		}()
		go func() {
			<-start
			for range 30 {
				clusters, err := api.deps.CrossCourse.ListClusters(ctx, 30)
				if err != nil {
					errs <- err
					return
				}
				if len(clusters) == 0 || clusters[0].CourseCount != 3 || len(clusters[0].Members) != 3 {
					errs <- fmt.Errorf("read observed a partial snapshot: %+v", clusters)
					return
				}
			}
			errs <- nil
		}()
		close(start)
		for range 3 {
			if err := <-errs; err != nil {
				t.Error(err)
			}
		}
		if t.Failed() {
			return
		}
		latestGlobalID := <-globalDone
		var current crosscourse.AnalyzeReport
		call(t, http.MethodGet, list, "", http.StatusOK, &current)
		if len(current.Clusters) == 0 || current.Clusters[0].ID != latestGlobalID || len(current.Clusters[0].TransferHints) != 2 {
			t.Fatalf("final snapshot lost global results or transfer hints: %+v", current.Clusters)
		}
	})
}
