package rag

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

type batchTransport func(*http.Request) (*http.Response, error)

func (f batchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestEmbeddingClientProviderBatchBoundaries(t *testing.T) {
	for _, tt := range []struct {
		base  string
		limit int
	}{{"", 10}, {"https://dashscope-intl.aliyuncs.com", 10}, {"https://api.siliconflow.cn", 32}, {"https://example.org", 12}} {
		for _, n := range []int{0, 1, 10, 11, 12, 32, 33, 60} {
			c := NewEmbeddingClient(nil)
			var sizes []int
			c.SetTransport(batchTransport(func(r *http.Request) (*http.Response, error) {
				var req struct{ Input []string }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Fatal(err)
				}
				sizes = append(sizes, len(req.Input))
				var data []string
				for i := len(req.Input) - 1; i >= 0; i-- {
					data = append(data, fmt.Sprintf("{\"index\":%d,\"embedding\":[%s,1]}", i, req.Input[i]))
				}
				body := fmt.Sprintf("{\"data\":[%s],\"usage\":{\"total_tokens\":%d}}", strings.Join(data, ","), len(req.Input)*2)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			}))
			var in []string
			for i := range n {
				in = append(in, fmt.Sprint(i))
			}
			got, err := c.EmbedTexts(t.Context(), "fixture", tt.base, "fixture-model", "", in)
			if err != nil || len(got.Vectors) != n || got.PromptTokens != int64(n*2) {
				t.Fatalf("count %d, %v %v", n, got, err)
			}
			if len(sizes) != (n+tt.limit-1)/tt.limit || len(sizes) > 0 && slices.Max(sizes) > tt.limit {
				t.Errorf("base %s n=%d batches %v", tt.base, n, sizes)
			}
			for i, v := range got.Vectors {
				if v[0] != float32(i) {
					t.Fatal("wrong order")
				}
			}
		}
	}
}

func TestEmbeddingRejectsCrossBatchDimensionChange(t *testing.T) {
	calls := 0
	srv := embeddingTestServer(t, func(in []string) [][]float32 {
		calls++
		if calls == 1 {
			return repeatEmbedding(len(in), []float32{1, 1})
		}
		return repeatEmbedding(len(in), []float32{1, 1, 1})
	})
	result, err := NewEmbeddingClient(nil).EmbedTexts(t.Context(), "fixture", srv.URL, "fixture-model", "", make([]string, 13))
	if err == nil || len(result.Vectors) != 0 || calls != 2 {
		t.Fatalf("partial result: %v calls=%d", err, calls)
	}
}

func TestEmbeddingConfigurationFailureBacksOff(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(400) }))
	defer srv.Close()
	c := NewEmbeddingClient(nil)
	for _, key := range []string{"first", "first", "second"} {
		_, err := c.EmbedTexts(t.Context(), key, srv.URL, "fixture-model", "", []string{"test"})
		if err == nil {
			t.Fatal("expected failure")
		}
	}
	if calls != 2 {
		t.Fatal(calls)
	}
}
