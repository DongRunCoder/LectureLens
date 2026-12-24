package secrets

import (
	"net/http"
	"testing"
)

func TestPACAndDirectRespectHostAndBypassLoopback(t *testing.T) {
	v := NewVault()
	const origin = "https://api.deepgram.com/v1/listen"
	custom := "socks5://127.0.0.1:7080"
	direct := "direct"
	v.Apply(Patch{SystemProxies: map[string]string{"api.deepgram.com": custom, "api.deepseek.com": ""}})
	assertProxy := func(target, want string) {
		t.Helper()
		r, _ := http.NewRequest("GET", target, nil)
		u, err := v.Proxy(r)
		if err != nil || want == "" && u != nil || want != "" && (u == nil || u.String() != want) {
			t.Fatalf("got %v %v", u, err)
		}
	}
	assertProxy(origin, custom)
	assertProxy("https://api.deepseek.com", "")
	v.Apply(Patch{ProxyMode: &direct, ProxyURL: &custom})
	assertProxy(origin, "")
	mode := "custom"
	v.Apply(Patch{ProxyMode: &mode})
	assertProxy(origin, custom)
	assertProxy("http://127.0.0.1:11434/api/chat", "")
}

func TestCustomRouteDoesNotForwardPreviousHostKey(t *testing.T) {
	v := NewVault()
	first, second := "https://one.example/v1", "https://two.example/v1"
	key, model := "fixture-key", "chat"
	v.Apply(Patch{CustomLLMBaseURL: &first, CustomLLMAPIKey: &key, CustomLLMModel: &model})
	if len(v.ResolveChatChain("")) != 1 {
		t.Fatal("not configured")
	}
	v.Apply(Patch{CustomLLMBaseURL: &second})
	if len(v.ResolveChatChain("")) != 0 {
		t.Fatal("stale custom key transferred to a new destination")
	}
}

func TestRoutingDefaultModelSelection(t *testing.T) {
	v := NewVault()
	v.Set(ProviderDeepSeek, "fixture")
	for role, want := range map[string]string{"deepseek-chat": "deepseek-flash", "deepseek-reasoner": "deepseek-v4-pro"} {
		if v.ResolveChatChain(role)[0].Model != want {
			t.Fatal(role)
		}
	}
	chat, reasoner, clear := "deepseek-chat", "deepseek-reasoner", ""
	v.Apply(Patch{DeepSeekChatModel: &chat, DeepSeekReasonerModel: &reasoner})
	if v.ResolveChatChain(chat)[0].Model != chat || v.ResolveChatChain(reasoner)[0].Model != reasoner {
		t.Fatal("renamed explicit model")
	}
	v.Apply(Patch{DeepSeekChatModel: &clear})
	if v.ResolveChatChain(chat)[0].Model != "deepseek-flash" || v.ResolveChatChain(reasoner)[0].Model != reasoner {
		t.Fatal("patch lost explicit value")
	}
}

func TestPACProtocolAndStableCredentialGeneration(t *testing.T) {
	v := NewVault()
	rev := v.ChatRevision()
	_, done := v.DeepgramCredentials()
	routes := map[string]string{"api.deepgram.com": "", "wss://api.deepgram.com": "http://127.0.0.1:8111"}
	v.Apply(Patch{SystemProxies: routes})
	routes["wss://api.deepgram.com"] = ""
	req, _ := http.NewRequest("GET", "wss://api.deepgram.com/v1/listen", nil)
	got, err := v.Proxy(req)
	req.URL.Scheme = "https"
	req.Header.Set("Upgrade", "websocket")
	upgraded, _ := v.Proxy(req)
	if upgraded == nil || upgraded.Port() != "8111" {
		t.Fatal("missing websocket PAC", upgraded)
	}
	_, now := v.DeepgramCredentials()
	if err != nil || got == nil || got.Port() != "8111" || rev != v.ChatRevision() || done != now {
		t.Fatal(got, err)
	}
}
