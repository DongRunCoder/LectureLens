package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
)

func TestRoutingPatchValidationAndStatus(t *testing.T) {
	h, v := newTestHandler(t)
	for _, bad := range []string{
		`"custom_llm_base_url":"http://example.org"`, `"custom_llm_base_url":"https://169.254.169.254"`, `"custom_llm_base_url":"https://[::ffff:127.0.0.1]"`,
		`"custom_llm_base_url":"https://user@example.org"`, `"local_llm_base_url":"http://example.org"`, `"proxy_url":"ftp://file"`, `"deepseek_chat_model":"sk-accidental-secret"`,
	} {
		req := httptest.NewRequest("POST", "/api/v1/secrets/sync", strings.NewReader(`{"deepseek":"test",`+bad+`}`))
		req.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 400 || v.Status().DeepSeek {
			t.Fatalf("accepted %s", bad)
		}
	}
	syncTestSecrets(t, h, `{"deepseek":"test","deepseek_chat_model":"override","custom_llm_api_key":"secret-not-visible","custom_llm_model":"sample","custom_llm_base_url":"https://example.com/v1","local_llm_enabled":false}`)
	chain := v.ResolveChatChain("deepseek-chat")
	if len(chain) != 2 || chain[0].Model != "override" || chain[1].Provider != "custom" {
		t.Fatal("wrong chain")
	}
	req := httptest.NewRequest("GET", "/api/v1/system/status", nil)
	req.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	for _, field := range []string{"features", "routes_health", "onboarding_needed", "local_llm", "circuit_state"} {
		if !strings.Contains(w.Body.String(), field) || strings.Contains(w.Body.String(), "secret-not-visible") {
			t.Fatal(field)
		}
	}
}

func TestUnrelatedKeyDoesNotResetOpenRoute(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(429) }))
	defer up.Close()
	client := llm.NewDeepSeekClient(up.URL, nil)
	srv := New(Dependencies{Token: "test-secret-session-token-123456", DeepSeek: client, DataDir: t.TempDir()})
	syncTestSecrets(t, srv.Handler(), `{"deepseek":"initial","local_llm_enabled":false}`)
	for range 2 {
		_, _ = client.ChatComplete(t.Context(), "initial", llm.ChatRequest{})
	}
	syncTestSecrets(t, srv.Handler(), `{"vision":"different"}`)
	if h := client.Health()[0]; h.State != "open" || h.Until == nil {
		t.Fatalf("lost cooldown: %+v", h)
	}
	syncTestSecrets(t, srv.Handler(), `{"deepseek":"replaced"}`)
	if client.Health()[0].State != "healthy" {
		t.Fatal("stale cooldown")
	}
}

func TestLocalFallbackUsesNativeContext(t *testing.T) {
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("cloud credentials sent locally")
		}
		switch r.URL.Path {
		case "/api/tags":
			w.Write([]byte(`{"models":[{"name":"qwen3:8b"}]}`))
		case "/api/chat":
			var body struct {
				Options struct {
					NumCtx int `json:"num_ctx"`
				}
			}
			json.NewDecoder(r.Body).Decode(&body)
			if body.Options.NumCtx != 8192 {
				t.Errorf("num_ctx=%d", body.Options.NumCtx)
			}
			w.Write([]byte(`{"message":{"content":"local answer"},"done":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer local.Close()
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(402) }))
	defer cloud.Close()
	c := llm.NewDeepSeekClient(cloud.URL, nil)
	srv := New(Dependencies{Token: "test-secret-session-token-123456", DeepSeek: c, DataDir: t.TempDir()})
	syncTestSecrets(t, srv.Handler(), `{"local_llm_base_url":"`+local.URL+`","deepseek":"secret"}`)
	out, err := c.ChatComplete(t.Context(), "secret", llm.ChatRequest{FeatureTag: "translation"})
	if err != nil || out.Content != "local answer" || out.Provider != "ollama" || out.EstimatedCost != 0 {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestRoutingStatusSeparatesDefaultsAndExplicitModels(t *testing.T) {
	h, v := newTestHandler(t)
	syncTestSecrets(t, h, `{"deepseek":"fixture-secret-private","deepseek_chat_model":"deepseek-chat","custom_llm_api_key":"other-fixture","custom_llm_base_url":"https://model.example/v1","custom_llm_model":"custom-1","deepseek_ocr_model":"legacy","system_proxies":{"private.fixture":"http://private.example:8000"},"local_llm_enabled":false}`)
	for _, override := range []bool{true, false} {
		if !override {
			syncTestSecrets(t, h, `{"deepseek_chat_model":""}`)
		}
		req := httptest.NewRequest("GET", "/api/v1/system/status", nil)
		req.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var status struct {
			Settings  map[string]any                                         `json:"routing_settings"`
			Models    []struct{ Provider, Capability, Model, Source string } `json:"effective_models"`
			Providers map[string]any
		}
		if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		if status.Providers["custom_llm"] != true || status.Settings["deepseek_ocr_model"] != "legacy" || status.Settings["local_llm_enabled"] != false || status.Settings["rerank_enabled"] != true {
			t.Fatal("missing settings")
		}
		for _, secret := range []string{"fixture-secret-private", "other-fixture", "private.example", "private.fixture", "Authorization"} {
			if strings.Contains(w.Body.String(), secret) {
				t.Fatal("secret in status")
			}
		}
		found := false
		for _, route := range status.Models {
			if route.Provider == "deepseek" && route.Capability == "chat" {
				found = true
				if route.Model != v.ResolveChatChain("deepseek-chat")[0].Model || override != (route.Source == "override") {
					t.Fatal(route)
				}
			}
		}
		if !found {
			t.Fatal("missing resolved model")
		}
	}
}
