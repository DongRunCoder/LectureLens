package llm

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func TestThreeTierChatFailoverAndUpstreamErrorClassification(t *testing.T) {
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
		if body["model"] != "deepseek-v4.1-flash" || body["enable_thinking"] != true || body["response_format"] != nil {
			t.Errorf("invalid DashScope reasoning payload: %v", body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "deepseek-v4.1-flash",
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
			{Provider: "qwen", Label: "阿里云百炼", BaseURL: tier3.URL, APIKey: "sk-qwen", Model: secrets.DefaultDashScopeChatModel},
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
	if resp.Provider != "qwen" || resp.Model != "deepseek-v4.1-flash" {
		t.Fatalf("expected DashScope Flash response, got %+v", resp)
	}
	if len(resp.FailoverLog) != 2 {
		t.Fatalf("expected 2 failover entries recording DeepSeek + SiliconFlow errors, got %+v", resp.FailoverLog)
	}
	if !strings.Contains(resp.FailoverLog[0], "insufficient_balance") || !strings.Contains(resp.FailoverLog[1], "rate_limited") || strings.Contains(resp.FailoverLog[0], "Insufficient Balance") || strings.Contains(resp.FailoverLog[1], "RPM rate limit") {
		t.Fatalf("expected only safe error categories in failover log, got %+v", resp.FailoverLog)
	}
	if len(called) < 3 || called[0] != "deepseek" || called[len(called)-1] != "qwen" {
		t.Fatalf("unexpected failover call order: %+v", called)
	}
}

func TestDashScopeFlashPreservesChatJSONAndToolModes(t *testing.T) {
	vault := secrets.NewVault()
	vault.Set(secrets.ProviderVision, "sk-test-dashscope")
	for _, tc := range []struct {
		name  string
		model string
		tools []ToolDef
	}{
		{name: "JSON grading", model: "deepseek-chat"},
		{name: "tool calling", model: "deepseek-reasoner", tools: []ToolDef{{Type: "function"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Model          string            `json:"model"`
					EnableThinking *bool             `json:"enable_thinking"`
					ResponseFormat map[string]string `json:"response_format"`
					Tools          []ToolDef         `json:"tools"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body.Model != "deepseek-v4.1-flash" || body.EnableThinking == nil || *body.EnableThinking {
					t.Errorf("expected non-thinking DashScope Flash payload, got %+v", body)
				}
				if len(tc.tools) == 0 && body.ResponseFormat["type"] != "json_object" ||
					len(tc.tools) > 0 && (body.ResponseFormat != nil || len(body.Tools) != len(tc.tools)) {
					t.Errorf("unexpected JSON/tool fields: %+v", body)
				}
				_, _ = w.Write([]byte(`{"model":"deepseek-v4.1-flash-1017","choices":[{"message":{"content":"{}"}}],"usage":{"prompt_tokens":2000,"prompt_tokens_details":{"cached_tokens":1000},"completion_tokens":1000}}`))
			}))
			defer upstream.Close()
			client := NewDeepSeekClient(upstream.URL, nil)
			client.SetChainResolver(func(model string) []ChatRouteTarget {
				source := vault.ResolveChatChain(model)[0]
				return []ChatRouteTarget{{Provider: source.Provider, BaseURL: upstream.URL, APIKey: source.APIKey, Model: source.Model}}
			})
			res, err := client.ChatComplete(context.Background(), "", ChatRequest{
				Model: tc.model, JSONMode: true, Tools: tc.tools,
				Messages: []ChatMessage{{Role: "user", Content: "Use the function or return JSON."}},
			})
			if err != nil {
				t.Fatal(err)
			}
			const expectedUSD = (0.04 + 2 + 8) / 7 / 1000
			if res.CacheHitTokens != 1000 || res.Currency != "USD" || math.Abs(res.EstimatedCost-expectedUSD) > 1e-12 {
				t.Errorf("wrong DashScope cache or cost: cache=%d cost=%.8f %s", res.CacheHitTokens, res.EstimatedCost, res.Currency)
			}
		})
	}
}

func TestSiliconFlowFlashSupportsJSONToolsAndReasoningFallback(t *testing.T) {
	const modelID = "deepseek-ai/DeepSeek-V4.1-Flash"
	vault := secrets.NewVault()
	vault.Set(secrets.ProviderSiliconFlow, "sk-test-siliconflow")
	for _, tc := range []struct {
		name, requested                   string
		tools, rejectThinking, expectJSON bool
		wantThinking                      []bool
	}{
		{name: "grading and Judge JSON", requested: "deepseek-chat", wantThinking: []bool{false}, expectJSON: true},
		{name: "retrieval tools", requested: "deepseek-chat", wantThinking: []bool{false}, tools: true},
		{name: "variant reasoning", requested: "deepseek-reasoner", wantThinking: []bool{true}},
		{name: "variant fast fallback", requested: "deepseek-reasoner", wantThinking: []bool{true, false}, rejectThinking: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []bool
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Model          string            `json:"model"`
					EnableThinking *bool             `json:"enable_thinking"`
					ResponseFormat map[string]string `json:"response_format"`
					Tools          []ToolDef         `json:"tools"`
					ToolChoice     string            `json:"tool_choice"`
					MaxTokens      int               `json:"max_tokens"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body.Model != modelID || body.EnableThinking == nil || body.MaxTokens != 700 {
					t.Errorf("unexpected SiliconFlow payload: %+v", body)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				thinking := *body.EnableThinking
				calls = append(calls, thinking)
				wantJSON := !thinking && (tc.expectJSON || tc.rejectThinking)
				if wantJSON != (body.ResponseFormat["type"] == "json_object") ||
					tc.tools != (len(body.Tools) == 1 && body.ToolChoice == "auto") {
					t.Errorf("incorrect JSON or tool request: %+v", body)
				}
				if tc.rejectThinking && thinking {
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				message := ChatMessage{Content: `{"score":100}`}
				if tc.tools {
					message = ChatMessage{ToolCalls: []ToolCall{{ID: "call-1", Type: "function", Function: ToolCallFunction{Name: "hybrid_search", Arguments: `{}`}}}}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": modelID + "-1214", "choices": []map[string]any{{"message": message}},
					"usage": map[string]any{"prompt_tokens": 2000, "completion_tokens": 1000, "prompt_tokens_details": map[string]int{"cached_tokens": 1000}},
				})
			}))
			defer upstream.Close()
			client := NewDeepSeekClient(upstream.URL, nil)
			client.SetChainResolver(func(model string) []ChatRouteTarget {
				var targets []ChatRouteTarget
				for _, source := range vault.ResolveChatChain(model) {
					targets = append(targets, ChatRouteTarget{
						Provider: source.Provider, Label: source.Label, BaseURL: upstream.URL, APIKey: source.APIKey, Model: source.Model, Thinking: source.Thinking,
					})
				}
				return targets
			})
			request := ChatRequest{Model: tc.requested, MaxTokens: 700, JSONMode: true,
				Messages: []ChatMessage{{Role: "user", Content: "Use the function or return JSON."}}}
			if tc.tools {
				request.Tools = []ToolDef{{Type: "function", Function: ToolFunctionDef{Name: "hybrid_search"}}}
			}
			resp, err := client.ChatComplete(context.Background(), "", request)
			if err != nil {
				t.Fatal(err)
			}
			const expectedUSD = (0.04 + 2 + 8) / 7 / 1000
			if !slices.Equal(calls, tc.wantThinking) || resp.Model != modelID+"-1214" || resp.CacheHitTokens != 1000 ||
				math.Abs(resp.EstimatedCost-expectedUSD) > 1e-12 || tc.tools != (len(resp.ToolCalls) == 1) {
				t.Errorf("calls=%v, unexpected response %+v", calls, resp)
			}
		})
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
