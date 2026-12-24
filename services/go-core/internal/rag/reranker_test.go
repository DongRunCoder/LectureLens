package rag

import (
	"context"
	"fmt"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestRerankFallBackAndIsolation(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			fmt.Fprint(w, `{"usage":{"total_tokens":1000},"output":{"results":[{"index":1,"relevance_score":0.8},{"index":0,"relevance_score":0.5}]}}`)
			return
		}
		w.WriteHeader(429)
	}))
	defer srv.Close()
	e, ledger, _ := embeddingTestCourse(t)
	e.rankRoutes = func() []rankRoute {
		return []rankRoute{{nil, llm.Route{Capability: "rerank", Provider: "qwen", BaseURL: srv.URL, Model: "gte-rerank-v2"}, "key"}}
	}
	list := []HybridHit{{FTSRank: 1}, {FTSRank: 2}}
	for i := 0; i < 5; i++ {
		hits, meta := e.rerank(context.Background(), "query", list, SearchOptions{LocalOnly: i == 4})
		if (i == 0) != meta.Reranked || meta.Reranked != (hits[0].FTSRank == 2) || list[0].FTSRank != 1 {
			t.Fatal(i, hits, meta)
		}
	}
	summary, err := ledger.GetUsageSummary(t.Context(), "")
	if err != nil || len(summary.Recent) != 3 || summary.AllTime.PromptTokens != 1000 {
		t.Fatal(summary, err)
	}
	for _, row := range summary.Recent {
		if row.Capability != "rerank" || (row.Status == "ok" && row.EstimatedCost != .0008) {
			t.Fatal(row)
		}
	}
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
}

func TestRerankerUsesResolvedSiliconFlow(t *testing.T) {
	v := secrets.NewVault()
	key, base, empty := "fixture", secrets.DefaultSiliconFlowBaseURL, ""
	v.Apply(secrets.Patch{Embedding: &key, EmbeddingBaseURL: &base})
	e := &Engine{}
	e.SetReranker(v)
	if got := e.rankRoutes(); len(got) != 1 || got[0].key != key {
		t.Fatal("missing inherited route")
	}
	v.Apply(secrets.Patch{SiliconFlow: &empty})
	if len(e.rankRoutes()) != 0 || !v.Status().Embedding {
		t.Fatal("dedicated key was removed")
	}
}

func TestRerankerRevocationCancelsPendingRequest(t *testing.T) {
	v := secrets.NewVault()
	v.Set(secrets.ProviderVision, "fixture")
	e, _, _ := embeddingTestCourse(t)
	e.SetReranker(v)
	started := make(chan struct{})
	e.embedder.SetTransport(batchTransport(func(r *http.Request) (*http.Response, error) {
		close(started)
		<-r.Context().Done()
		return nil, r.Context().Err()
	}))
	done := make(chan RetrievalMeta, 1)
	go func() { _, meta := e.rerank(t.Context(), "query", make([]HybridHit, 2), SearchOptions{}); done <- meta }()
	<-started
	v.Set(secrets.ProviderVision, "")
	select {
	case result := <-done:
		if result.Reranked {
			t.Fatal("accepted revoked result")
		}
	case <-time.After(time.Second):
		t.Fatal("request was not interrupted")
	}
}
