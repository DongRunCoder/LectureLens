package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestInFlightCourseGraphKeepsCurrentMaterialsAndCredentials(t *testing.T) {
	for _, tc := range []struct {
		name string
		code string
	}{
		{name: "delete material", code: "graph_sources_changed"},
		{name: "delete material and rebuild", code: "graph_sources_changed"},
		{name: "newer graph publishes first", code: "graph_sources_changed"},
		{name: "revoke then restore chat key", code: "graph_credentials_changed"},
		{name: "retry after key revocation", code: "graph_credentials_changed"},
		{name: "unchanged sources and credentials"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			dir := t.TempDir()
			store, err := db.Open(filepath.Join(dir, "graph.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			r := repo.New(store)
			course, err := r.CreateCourse(ctx, "ALG", "Graph fixture", "")
			if err != nil {
				t.Fatal(err)
			}
			addSlide := func(title, topic string) repo.Document {
				t.Helper()
				doc, _, err := r.CreateDocumentWithPages(ctx, repo.Document{
					CourseID: course.ID, DocType: "slides", Title: title, FilePath: title + ".pdf", SHA256: title,
				}, []repo.DocumentPage{{PageNo: 1, RawText: "A slide about " + topic + ".", Keywords: []string{topic}}})
				if err != nil {
					t.Fatal(err)
				}
				return doc
			}
			deleted := addSlide("Deleted notes", "Eigenvalues")
			addSlide("Remaining notes", "Linear transformations")

			arrived := make(chan bool, 1)
			reply := make(chan struct{}, 1)
			var upstreamCalls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if upstreamCalls.Add(1) == 1 {
					var body struct {
						Messages []struct{ Content string }
					}
					err := json.NewDecoder(req.Body).Decode(&body)
					arrived <- err == nil && len(body.Messages) > 1 && strings.Contains(body.Messages[1].Content, "Deleted notes")
					select {
					case <-reply:
					case <-ctx.Done():
						return
					}
					if tc.name == "retry after key revocation" {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
				}
				content := `{"nodes":[{"name":"Eigenvalues","source_refs":["[Slide 1 · Deleted notes]"]}],"edges":[]}`
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": content}}}})
			}))
			defer upstream.Close()
			defer cancel()
			client := llm.NewDeepSeekClient(upstream.URL, r)
			engine := rag.NewEngine(store, r, client)
			h := New(Dependencies{Store: store, Repo: r, DataDir: dir, RAG: engine,
				DeepSeek: client, Token: "test-secret-session-token-123456"}).Handler()
			const setKey = `{"deepseek":"sk-fixture-in-flight-graph"}`
			syncTestSecrets(t, h, setKey)
			request := func(method, suffix string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(method, "/api/v1/courses/"+course.ID+suffix, nil).WithContext(ctx)
				req.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
				res := httptest.NewRecorder()
				h.ServeHTTP(res, req)
				return res
			}
			finished := make(chan *httptest.ResponseRecorder, 1)
			go func() { finished <- request(http.MethodPost, "/graph/build") }()
			select {
			case sawSource := <-arrived:
				if !sawSource {
					t.Fatal("the old model request did not include the fixture material")
				}
			case <-ctx.Done():
				t.Fatal("graph rebuild did not reach the model")
			}

			var wantNode string
			switch tc.name {
			case "delete material", "delete material and rebuild":
				if err := r.DeleteDocument(ctx, deleted.ID); err != nil {
					t.Fatal(err)
				}
				if tc.name == "delete material and rebuild" {
					if _, err := engine.BuildCourseConceptGraph(ctx, course.ID, ""); err != nil {
						t.Fatal(err)
					}
					wantNode = "Linear transformations"
				}
			case "newer graph publishes first":
				if _, err := engine.UpsertConceptNode(ctx, course.ID, "Newer graph", "", nil); err != nil {
					t.Fatal(err)
				}
				wantNode = "Newer graph"
			case "revoke then restore chat key", "retry after key revocation":
				syncTestSecrets(t, h, `{"deepseek":""}`)
				syncTestSecrets(t, h, setKey)
			case "unchanged sources and credentials":
				wantNode = "Eigenvalues"
			}
			reply <- struct{}{}
			select {
			case res := <-finished:
				wantStatus := http.StatusOK
				if tc.code != "" {
					wantStatus = http.StatusConflict
				}
				if res.Code != wantStatus || !strings.Contains(res.Body.String(), tc.code) {
					t.Errorf("rebuild response = %d %s, want %d %s", res.Code, res.Body, wantStatus, tc.code)
				}
			case <-ctx.Done():
				t.Fatal("graph rebuild did not return")
			}
			if calls := upstreamCalls.Load(); calls != 1 {
				t.Errorf("graph request made %d upstream calls, want one", calls)
			}

			res := request(http.MethodGet, "/graph")
			var graph rag.CourseGraph
			if err := json.Unmarshal(res.Body.Bytes(), &graph); err != nil || res.Code != http.StatusOK {
				t.Fatalf("read persisted graph: %d %s (%v)", res.Code, res.Body, err)
			}
			if wantNode == "" {
				if len(graph.Nodes) != 0 {
					t.Fatalf("stale cloud graph persisted: %+v", graph)
				}
			} else if len(graph.Nodes) != 1 || graph.Nodes[0].Name != wantNode {
				t.Fatalf("persisted graph = %+v, want only %q", graph, wantNode)
			}
		})
	}
}
