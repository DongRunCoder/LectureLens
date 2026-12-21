package rag

import (
	"context"
	"fmt"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestRerankFallBackAndIsolation(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			fmt.Fprint(w, `{"output":{"results":[{"index":1,"relevance_score":0.8},{"index":0,"relevance_score":0.5}]}}`)
			return
		}
		w.WriteHeader(429)
	}))
	defer srv.Close()
	e, _, _ := embeddingTestCourse(t)
	e.rankRoutes = func() []rankRoute {
		return []rankRoute{{llm.Route{Capability: "rerank", Provider: "qwen", BaseURL: srv.URL, Model: "gte-rerank-v2"}, "key"}}
	}
	list := []HybridHit{{FTSRank: 1}, {FTSRank: 2}}
	for i := 0; i < 5; i++ {
		hits, meta := e.rerank(context.Background(), "query", list, SearchOptions{LocalOnly: i == 4})
		if (i == 0) != meta.Reranked || meta.Reranked != (hits[0].FTSRank == 2) || list[0].FTSRank != 1 {
			t.Fatal(i, hits, meta)
		}
	}
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
}
