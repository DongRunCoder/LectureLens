package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

func TestDeepSeekBalanceCacheAndErrors(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user/balance" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") == "Bearer bad-key" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"secret internal leak"}`))
			return
		}
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"is_available": true,
			"balance_infos": []map[string]string{
				{"currency": "CNY", "total_balance": "42.50", "granted_balance": "10.00", "topped_up_balance": "32.50"},
			},
		})
	}))
	defer srv.Close()

	client := NewDeepSeekClient(srv.URL, nil)
	ctx := context.Background()

	first, err := client.FetchBalance(ctx, "sk-valid-1", false)
	if err != nil || !first.Available || first.Cached || len(first.Balances) != 1 || first.Balances[0].TotalBalance != "42.50" {
		t.Fatalf("unexpected first balance: %+v err=%v", first, err)
	}
	second, err := client.FetchBalance(ctx, "sk-valid-1", false)
	if err != nil || !second.Cached || hits.Load() != 1 {
		t.Fatalf("expected cached balance with 1 upstream hit, got cached=%v hits=%d", second.Cached, hits.Load())
	}
	third, err := client.FetchBalance(ctx, "sk-valid-1", true)
	if err != nil || third.Cached || hits.Load() != 2 {
		t.Fatalf("expected force refresh with 2 upstream hits, got cached=%v hits=%d", third.Cached, hits.Load())
	}

	_, err = client.FetchBalance(ctx, "bad-key", false)
	var perr *ProviderError
	if !errors.As(err, &perr) || perr.Code != "invalid_api_key" {
		t.Fatalf("expected sanitized invalid_api_key error, got %v", err)
	}
}

func TestDeepSeekChatCompletionLogsUsageAndCacheHit(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "llm.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()
	r := repo.New(store)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "deepseek-chat",
			"choices": []map[string]any{
				{"message": map[string]any{"content": "中文意译：海森矩阵是正定的。"}},
			},
			"usage": map[string]any{
				"prompt_tokens":           2000,
				"prompt_cache_hit_tokens": 1600,
				"completion_tokens":       150,
			},
		})
	}))
	defer srv.Close()

	client := NewDeepSeekClient(srv.URL, r)
	run := trace.NewTracer(store).StartRun(context.Background(), "translator", "course-ml", "", "")
	resp, err := client.ChatComplete(run.Context(context.Background()), "sk-valid", ChatRequest{
		Model:      "deepseek-chat",
		FeatureTag: "live_translate",
		CourseID:   "course-ml",
		Messages:   []ChatMessage{{Role: "user", Content: "The Hessian matrix is positive definite."}},
	})
	if err != nil {
		t.Fatalf("ChatComplete failed: %v", err)
	}
	if resp.CacheHitTokens != 1600 || resp.EstimatedCost <= 0 {
		t.Fatalf("unexpected response usage: %+v", resp)
	}

	detail, err := trace.NewTracer(store).GetRunDetail(context.Background(), run.ID())
	if err != nil || len(detail.Calls) != 1 || detail.Calls[0].CacheHitRatio != 0.8 || detail.Calls[0].Budget.History == 0 || detail.Calls[0].ProviderRoute.Provider != "deepseek" {
		t.Fatal(err, detail)
	}
	runs, err := trace.NewTracer(store).ListRuns(context.Background(), "course-ml", "", 10)
	if err != nil || len(runs) != 1 || runs[0].CacheHitRatio != .8 || detail.Run.CacheHitRatio != .8 {
		t.Fatal(err, runs)
	}
	summary, err := r.GetUsageSummary(context.Background(), "course-ml")
	if err != nil || summary.Today.Requests != 1 || summary.Today.CacheHitTokens != 1600 {
		t.Fatalf("usage was not recorded cleanly: %+v err=%v", summary, err)
	}
}

type wireCapture func(*http.Request) (*http.Response, error)

func (f wireCapture) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestExplicitModelIsNeverRenamed(t *testing.T) {
	for _, model := range []string{"deepseek-chat", "deepseek-reasoner", "custom-model"} {
		c := NewDeepSeekClient("", nil)
		c.httpClient.Transport = wireCapture(func(r *http.Request) (*http.Response, error) {
			var body struct{ Model string }
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != model {
				t.Errorf("requested %s got %s", model, body.Model)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"ok"}}]}`))}, nil
		})
		if _, err := c.ChatComplete(t.Context(), "fixture", ChatRequest{Model: model}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUsageKeepsPaidInvalidResponseAndRetry(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer first" {
			w.Write([]byte(`{"usage":{"prompt_tokens":1000}}`))
			return
		}
		w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer srv.Close()
	c := NewDeepSeekClient(srv.URL, r)
	c.SetChainResolver(func(string) []ChatRouteTarget {
		return []ChatRouteTarget{
			{Provider: "qwen", Model: "deepseek-v4.1-flash", BaseURL: srv.URL, APIKey: "first"},
			{Provider: "siliconflow", Model: "unknown", BaseURL: srv.URL, APIKey: "second"},
		}
	})
	if _, err := c.ChatComplete(t.Context(), "key", ChatRequest{Model: "deepseek-chat", FeatureTag: "live_translate", Messages: []ChatMessage{{Role: "user", Content: "hello"}}}); err != nil {
		t.Fatal(err)
	}
	sum, err := r.GetUsageSummary(t.Context(), "")
	if err != nil || len(sum.Recent) != 2 || sum.Recent[0].AttemptID == sum.Recent[1].AttemptID {
		t.Fatal(sum, err)
	}
	for _, row := range sum.Recent {
		if row.RequestKind != "realtime" || (row.Provider == "qwen" && (row.EstimatedCost != .002 || row.Currency != "CNY" || row.Status != "invalid_response")) || (row.Provider == "siliconflow" && (row.UsageSource != "missing" || row.Status != "ok")) {
			t.Fatal(row)
		}
	}
}
