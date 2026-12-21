package llm

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func TestLMStudioProbeAndServerSentEvents(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			w.Write([]byte(`{"models":[{"name":"text-embedding-bge-m3"}]}`))
		case "/v1/models":
			w.Write([]byte(`{"data":[{"id":"text-embedding-bge-m3"},{"id":"qwen3-8b"}]}`))
		case "/v1/chat/completions":
			var in struct{ Model string }
			json.NewDecoder(r.Body).Decode(&in)
			if in.Model != "qwen3-8b" || r.Header.Get("Authorization") != "" {
				t.Error("unexpected route")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Write([]byte("data: " + `{"choices":[{"delta":{"content":"hello"},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"))
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer srv.Close()
	v := secrets.NewVault()
	base := srv.URL + "/v1"
	v.Apply(secrets.Patch{LocalLLMBaseURL: &base})
	cfg := v.Settings()
	v.SetLocal(cfg, ProbeLocal(t.Context(), cfg))
	c := NewDeepSeekClient("", nil)
	c.SetChainResolver(func(model string) []ChatRouteTarget {
		var out []ChatRouteTarget
		for _, s := range v.ResolveChatChain(model) {
			out = append(out, ChatRouteTarget{Provider: s.Provider, BaseURL: s.BaseURL, APIKey: s.APIKey, Model: s.Model})
		}
		return out
	})
	var buf strings.Builder
	res, err := c.ChatStream(t.Context(), ChatRequest{}, func(d Delta) error { buf.WriteString(d.Content); return nil })
	if err != nil || res.Provider != "lmstudio" || res.EstimatedCost != 0 || buf.String() != "hello" {
		t.Fatalf("%+v %v", res, err)
	}
}
