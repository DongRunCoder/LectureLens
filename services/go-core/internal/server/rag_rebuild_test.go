package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestInFlightRAGSearchRejectsReplacedEmbeddingCredential(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	arrived, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	finish := func() { releaseOnce.Do(func() { close(release) }) }
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var input struct{ Input []string }
		if err := json.NewDecoder(req.Body).Decode(&input); err != nil || len(input.Input) != 1 {
			http.Error(w, "invalid fixture input", http.StatusBadRequest)
			return
		}
		if calls.Add(1) == 2 {
			close(arrived)
			<-release
		}
		_, _ = w.Write([]byte(`{"data":[{"index":0,"embedding":[1,0]}]}`))
	}))
	defer upstream.Close()
	defer finish()
	store, err := db.Open(filepath.Join(t.TempDir(), "embedding-revocation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	repository := repo.New(store)
	course, err := repository.CreateCourse(ctx, "VEC", "Embedding fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := repository.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, DocType: "slides", Title: "Vectors", SHA256: "vector-fixture",
	}, []repo.DocumentPage{{PageNo: 1, RawText: "The old embedding retrieved this vector-only excerpt."}}); err != nil {
		t.Fatal(err)
	}
	srv := New(Dependencies{Store: store, Repo: repository, Token: "test-secret-session-token-123456"})
	srv.embeddingClient().SetTransport(embeddingFixtures{"vector.example": upstream.URL})
	handler := srv.Handler()
	config := `{"embedding":"sk-fixture-vector-key","embedding_base_url":"https://vector.example","embedding_model":"fixture-vector"}`
	syncTestSecrets(t, handler, config)
	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/courses/"+course.ID+"/rag/"+path, strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	if result := post("index", ""); result.Code != http.StatusOK || !strings.Contains(result.Body.String(), `"embedded_new":1`) {
		t.Fatalf("failed to create the cloud index: %d %s", result.Code, result.Body)
	}
	const query = `{"query":"independent semantic probe"}`
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- post("search", query) }()
	select {
	case <-arrived:
	case <-ctx.Done():
		t.Fatal("the vector request did not reach the fixture provider")
	}
	syncTestSecrets(t, handler, `{"embedding":""}`)
	syncTestSecrets(t, handler, config)
	finish()
	select {
	case response := <-result:
		if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), `"course_result_credentials_changed"`) ||
			strings.Contains(response.Body.String(), "vector-only excerpt") {
			t.Fatalf("reusing the same key must not revive its in-flight search: %d %s", response.Code, response.Body)
		}
	case <-ctx.Done():
		t.Fatal("the stale request did not finish")
	}
	if fresh := post("search", query); fresh.Code != http.StatusOK || !strings.Contains(fresh.Body.String(), "vector-only excerpt") {
		t.Fatalf("a new search using the current key should succeed: %d %s", fresh.Code, fresh.Body)
	}
}

func TestManualRAGRebuildRefreshesAndPublishesOneProvider(t *testing.T) {
	ctx := context.Background()
	type providerCalls struct {
		offline atomic.Bool
		batches atomic.Int32
	}
	mockProvider := func(key string, dimensions int) (string, *providerCalls) {
		calls := &providerCalls{}
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			var payload struct {
				Input []string `json:"input"`
			}
			if req.Header.Get("Authorization") != "Bearer "+key || req.URL.Path != "/embeddings" || json.NewDecoder(req.Body).Decode(&payload) != nil {
				http.Error(w, "Unexpected fixture request", http.StatusBadRequest)
				return
			}
			if len(payload.Input) > 1 {
				calls.batches.Add(1)
			}
			if calls.offline.Load() {
				http.Error(w, "Simulated provider outage", http.StatusServiceUnavailable)
				return
			}
			vector := make([]float32, dimensions)
			vector[0] = 1
			data := make([]map[string]any, len(payload.Input))
			for i := range data {
				data[i] = map[string]any{"index": i, "embedding": vector}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		}))
		t.Cleanup(upstream.Close)
		return upstream.URL, calls
	}
	const model, primaryKey, backupKey = "same-model", "fixture-primary", "fixture-backup"
	localPrimary, primary := mockProvider(primaryKey, 2)
	localBackup, backup := mockProvider(backupKey, 3)
	const primaryURL, backupURL = "https://primary.example", "https://backup.example"
	store, err := db.Open(filepath.Join(t.TempDir(), "rag-rebuild.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	repository := repo.New(store)
	course, err := repository.CreateCourse(ctx, "REBUILD", "Rebuild fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = repository.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, DocType: "slides", Title: "Fixture notes", SHA256: "fixture",
	}, []repo.DocumentPage{{PageNo: 1, RawText: "needle first page"}, {PageNo: 2, RawText: "needle second page"}})
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Dependencies{Store: store, Repo: repository, Token: "test-secret-session-token-123456"})
	srv.embeddingClient().SetTransport(embeddingFixtures{"primary.example": localPrimary, "backup.example": localBackup})
	syncTestSecrets(t, srv.Handler(), `{"embedding":"`+primaryKey+`","embedding_base_url":"`+primaryURL+`","embedding_model":"`+model+`"}`)
	// External vendor defaults are replaced with a second loopback fixture for this test.
	srv.deps.RAG.SetEmbeddingChainResolver(func() []rag.EmbeddingRouteTarget {
		return []rag.EmbeddingRouteTarget{{Provider: "backup", Label: "Fixture backup", BaseURL: backupURL, APIKey: backupKey, Model: model}}
	})
	srv.deps.RAG.Embedder().SetCredentialCheck(func(key, endpoint, requestModel string) bool {
		return requestModel == model && (key == primaryKey && endpoint == primaryURL+"/embeddings" || key == backupKey && endpoint == backupURL+"/embeddings")
	})
	post := func(path, body string, result any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/courses/"+course.ID+"/rag/"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
		res := httptest.NewRecorder()
		srv.Handler().ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d %s", path, res.Code, res.Body.String())
		}
		if err := json.NewDecoder(res.Body).Decode(result); err != nil {
			t.Fatal(err)
		}
	}
	rebuild := func() rag.IndexReport {
		var result rag.IndexReport
		post("index", "", &result)
		return result
	}
	search := func() rag.SearchResult {
		var result rag.SearchResult
		post("search", `{"query":"needle","limit":3}`, &result)
		return result
	}
	if result := rebuild(); result.EmbeddedNew != 2 || primary.batches.Load() != 1 {
		t.Fatalf("initial index: %+v", result)
	}
	if result := rebuild(); result.SkippedCached != 0 || result.EmbeddedNew != 2 || primary.batches.Load() != 2 || backup.batches.Load() != 0 {
		t.Fatalf("manual rebuild must re-embed sources despite a healthy old index: %+v", result)
	}
	primary.offline.Store(true)
	if result := rebuild(); result.Provider != "backup" || result.EmbeddedNew != 2 || len(result.FailoverLog) != 1 || primary.batches.Load() != 3 || backup.batches.Load() != 1 {
		t.Fatalf("primary outage must build a fresh backup index: %+v", result)
	}
	if result := search(); result.Mode != "hybrid_rrf" || len(result.Hits) != 2 {
		t.Fatalf("backup vectors were not searchable during the primary outage: %+v", result)
	}
	backup.offline.Store(true)
	if result := rebuild(); result.EmbeddedNew != 0 || result.DegradedReason == "" || len(result.FailoverLog) != 2 || backup.batches.Load() != 2 {
		t.Fatalf("cached backup must also report offline when unreachable: %+v", result)
	}
	if result := search(); result.Mode != "fts_only" || len(result.Hits) != 2 {
		t.Fatalf("both providers are down, want lexical fallback: %+v", result)
	}
	var count int
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM knowledge_embeddings WHERE course_id = ?`, course.ID).Scan(&count); err != nil || count != 4 {
		t.Fatalf("failed rebuild changed previous provider caches: count=%d err=%v", count, err)
	}

	if _, _, err := repository.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, DocType: "slides", Title: "New upload", SHA256: "new-upload",
	}, []repo.DocumentPage{{PageNo: 1, RawText: "needle imported after indexing"}}); err != nil {
		t.Fatal(err)
	}
	coverage := func() (int, int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/courses/"+course.ID+"/rag/index", nil)
		req.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
		res := httptest.NewRecorder()
		srv.Handler().ServeHTTP(res, req)
		var result struct {
			Total   int `json:"total_items"`
			Indexed int `json:"indexed_items"`
		}
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &result) != nil {
			t.Fatalf("index coverage: HTTP %d %s", res.Code, res.Body)
		}
		return result.Indexed, result.Total
	}
	primaryCalls := primary.batches.Load()
	if indexed, total := coverage(); indexed != 2 || total != 3 || primary.batches.Load() != primaryCalls {
		t.Fatalf("status must show stale coverage without contacting providers: %d/%d", indexed, total)
	}
	primary.offline.Store(false)
	if result := rebuild(); result.EmbeddedNew != 3 || result.SkippedCached != 0 {
		t.Fatalf("manual rebuild must refresh both existing sources and the new upload: %+v", result)
	}
	if indexed, total := coverage(); indexed != 3 || total != 3 {
		t.Fatalf("index coverage not refreshed: %d/%d", indexed, total)
	}
}

func TestAsyncIndexCancelBlocksPublication(t *testing.T) {
	st, e := db.Open(filepath.Join(t.TempDir(), "index.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer st.Close()
	api := New(Dependencies{Store: st, Token: "test-secret-session-token-123456"})
	r, ctx := api.deps.Repo, t.Context()
	c, _ := r.CreateCourse(ctx, "M", "Test", "")
	_, _, e = r.CreateDocumentWithPages(ctx, repo.Document{CourseID: c.ID, DocType: "slides", Title: "Lesson", SHA256: "id"}, []repo.DocumentPage{{PageNo: 1, RawText: "learning algorithms"}})
	if e != nil {
		t.Fatal(e)
	}
	entered, release := make(chan struct{}, 1), make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		entered <- struct{}{}
		<-release
		_, _ = w.Write([]byte(`{"data":[{"index":0,"embedding":[1,0]}]}`))
	}))
	defer up.Close()
	syncTestSecrets(t, api.Handler(), `{"embedding":"fixture","embedding_base_url":"https://primary.example","embedding_model":"test-model"}`)
	api.embeddingClient().SetTransport(embeddingFixtures{"primary.example": up.URL})
	req := httptest.NewRequest("POST", "/api/v1/courses/"+c.ID+"/rag/index", nil)
	req.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
	req.Header.Set("Prefer", "respond-async")
	res := httptest.NewRecorder()
	api.Handler().ServeHTTP(res, req)
	var body struct {
		ID string `json:"job_id"`
	}
	if res.Code != 202 || json.Unmarshal(res.Body.Bytes(), &body) != nil || body.ID == "" {
		t.Fatal(res.Code, res.Body)
	}
	done := make(chan struct{})
	go func() { defer close(done); api.processBatch(ctx, body.ID) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		close(release)
		<-done
		t.Fatal("no request")
	}
	_, e = r.ControlJob(ctx, body.ID, "cancel")
	close(release)
	<-done
	if e != nil {
		t.Fatal(e)
	}
	j, _ := r.GetJob(ctx, body.ID)
	var n int
	if e := st.DB().QueryRow("SELECT count(*) FROM course_embedding_publications").Scan(&n); e != nil || j.State != "cancelled" || n != 0 {
		t.Fatal(j, n, e)
	}
}
