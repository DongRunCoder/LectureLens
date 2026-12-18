package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func TestThreeTierChatFailoverAndUpstreamErrorPassthrough(t *testing.T) {
	called := make([]string, 0, 3)

	tier1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = append(called, "deepseek")
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = w.Write([]byte(`{"error":{"message":"Insufficient Balance on DeepSeek Official"}}`))
	}))
	defer tier1.Close()

	tier2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = append(called, "siliconflow")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["model"] != "deepseek-ai/DeepSeek-R1" {
			t.Errorf("expected SiliconFlow R1 model, got %v", body["model"])
		}
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"code":20042,"message":"SiliconFlow RPM rate limit exceeded"}`))
	}))
	defer tier2.Close()

	tier3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = append(called, "qwen")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["model"] != "deepseek-r1" {
			t.Errorf("expected DashScope deepseek-r1 model, got %v", body["model"])
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "deepseek-r1",
			"choices": []map[string]any{
				{"finish_reason": "stop", "message": map[string]any{"content": "Bellman optimal backup verified"}},
			},
			"usage": map[string]any{"prompt_tokens": 50, "completion_tokens": 20},
		})
	}))
	defer tier3.Close()

	client := NewDeepSeekClient(tier1.URL, nil)
	client.SetChainResolver(func(_ string) []ChatRouteTarget {
		return []ChatRouteTarget{
			{Provider: "deepseek", Label: "DeepSeek 官方", BaseURL: tier1.URL, APIKey: "sk-ds", Model: "deepseek-reasoner"},
			{Provider: "siliconflow", Label: "硅基流动", BaseURL: tier2.URL, APIKey: "sk-sf", Model: "deepseek-ai/DeepSeek-R1"},
			{Provider: "qwen", Label: "阿里云百炼", BaseURL: tier3.URL, APIKey: "sk-qwen", Model: "deepseek-r1"},
		}
	})

	resp, err := client.ChatComplete(context.Background(), "sk-ds", ChatRequest{
		Model:    "deepseek-reasoner",
		Messages: []ChatMessage{{Role: "user", Content: "Derive Bellman optimality"}},
		JSONMode: true,
	})
	if err != nil {
		t.Fatalf("expected Tier 3 DashScope fallback to succeed, got err=%v", err)
	}
	if resp.Provider != "qwen" || resp.Model != "deepseek-r1" {
		t.Fatalf("expected provider=qwen model=deepseek-r1, got %+v", resp)
	}
	if len(resp.FailoverLog) != 2 {
		t.Fatalf("expected 2 failover entries recording DeepSeek + SiliconFlow errors, got %+v", resp.FailoverLog)
	}
	if !strings.Contains(resp.FailoverLog[0], "Insufficient Balance") || !strings.Contains(resp.FailoverLog[1], "RPM rate limit") {
		t.Fatalf("expected exact upstream error passthrough in failover log, got %+v", resp.FailoverLog)
	}
	if len(called) < 3 || called[0] != "deepseek" || called[len(called)-1] != "qwen" {
		t.Fatalf("unexpected failover call order: %+v", called)
	}
}

func TestSecretMisplacementGuardAndScrubbing(t *testing.T) {
	v := secrets.NewVault()
	v.Set(secrets.ProviderSiliconFlow, "sk-real-siliconflow-secret123")
	v.SetEmbeddingEndpoint("https://api.siliconflow.cn/v1", "sk-accidentally-pasted-into-model")

	_, baseURL, model, ok := v.ResolveEmbeddingConfig()
	if !ok {
		t.Fatalf("expected siliconflow embedding config to resolve")
	}
	if baseURL != secrets.DefaultSiliconFlowBaseURL {
		t.Fatalf("expected siliconflow baseURL, got %q", baseURL)
	}
	if secrets.LooksLikeSecret(model) || model != secrets.DefaultSiliconFlowEmbeddingModel {
		t.Fatalf("expected mis-pasted secret in model field to auto-heal to %q, got %q", secrets.DefaultSiliconFlowEmbeddingModel, model)
	}
	if st := v.Status(); st.EmbeddingModel != secrets.DefaultSiliconFlowEmbeddingModel {
		t.Fatalf("expected Status().EmbeddingModel to reflect %q for siliconflow, got %q", secrets.DefaultSiliconFlowEmbeddingModel, st.EmbeddingModel)
	}

	raw := "硅基流动(sk-accidentally-pasted-into-model) Bearer eyJhbGciOiJIUzI1NiJ9 HTTP 400"
	scrubbed := ScrubSecrets(raw)
	if strings.Contains(scrubbed, "accidentally") || strings.Contains(scrubbed, "eyJhbGci") {
		t.Fatalf("ScrubSecrets failed to mask tokens: %q", scrubbed)
	}
	if !strings.Contains(scrubbed, "sk-***") || !strings.Contains(scrubbed, "Bearer ***") {
		t.Fatalf("expected masked placeholders in %q", scrubbed)
	}
}

func TestReasonerMaxTokensFloorPreventsJSONTruncation(t *testing.T) {
	var seenMaxTokens int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MaxTokens int `json:"max_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		seenMaxTokens = body.MaxTokens
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"deepseek-reasoner","choices":[{"finish_reason":"stop","message":{"content":"{\"ok\":true}"}}],"usage":{"prompt_tokens":10,"completion_tokens":20}}`))
	}))
	defer srv.Close()

	client := NewDeepSeekClient(srv.URL, nil)
	_, err := client.ChatComplete(context.Background(), "sk-test-ds", ChatRequest{
		Model: "deepseek-reasoner", MaxTokens: 1200, JSONMode: true,
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("ChatComplete error: %v", err)
	}
	if seenMaxTokens < 6144 {
		t.Fatalf("expected reasoner max_tokens floor >= 6144 to avoid CoT JSON truncation, got %d", seenMaxTokens)
	}
}
