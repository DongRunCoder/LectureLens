package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

type catalogFixture func(*http.Request) (*http.Response, error)

func (f catalogFixture) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestReadOnlyProviderProbes(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "probes.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "GET" || req.ContentLength > 0 {
			t.Errorf("unexpected request %s", req.Method)
		}
		switch req.URL.Path {
		case "/api/tags":
			io.WriteString(w, `{"models":[{"name":"llama"}]}`)
		case "/api/v1/users/self/profile":
			io.WriteString(w, `{"id":123,"name":"private"}`)
		case "/user/balance":
			io.WriteString(w, `{"is_available":true,"balance_infos":[]}`)
		default:
			t.Error(req.URL.Path)
			http.NotFound(w, req)
		}
	}))
	defer local.Close()
	vault := secrets.NewVault()
	key, base, enabled, model := "test-credential", "https://catalog.example/v1", true, "demo"
	vault.Apply(secrets.Patch{DeepSeek: &key, SiliconFlow: &key, Vision: &key, CloudASR: &key, CustomLLMAPIKey: &key, CustomLLMBaseURL: &base, CustomLLMModel: &model, LocalLLMEnabled: &enabled, LocalLLMBaseURL: &local.URL, CanvasBaseURL: &local.URL, CanvasToken: &key})
	srv := New(Dependencies{Store: store, Repo: r, Vault: vault, Token: "fixture", DeepSeek: llm.NewDeepSeekClient(local.URL, r)})
	srv.deps.Canvas.AllowTestHTTP = true
	calls := 0
	tr := catalogFixture(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != "GET" || req.Body != nil || (!strings.HasSuffix(req.URL.Path, "/models") && req.URL.Path != "/v1/projects") || !strings.HasSuffix(req.Header.Get("Authorization"), key) {
			t.Errorf("unexpected catalog request %s", req.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":[],"output":{"models":[]},"projects":[]}`))}, nil
	})
	for _, name := range []string{"deepseek", "siliconflow", "dashscope", "bailian_asr", "cloud_asr", "custom", "embedding", "local_llm", "canvas"} {
		got := srv.probeProvider(context.Background(), name, tr)
		data, _ := json.Marshal(got)
		if !got.OK || !got.Reachable || !got.IsProbe || strings.Contains(string(data), key) || strings.Contains(string(data), "private") {
			t.Errorf("%s %s", name, data)
		}
	}
	if calls != 6 {
		t.Fatal("catalog calls", calls)
	}
	got := srv.probeProvider(t.Context(), "custom", catalogFixture(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("private"))}, nil
	}))
	if got.OK || !got.Reachable || got.Supported || got.ErrorCode != "probe_unsupported" {
		t.Fatal(got)
	}
	sum, err := r.GetUsageSummary(t.Context(), "")
	if err != nil || sum.Total != 0 {
		t.Fatal(sum, err)
	}
	var n int
	if err := store.DB().QueryRow("SELECT count(*) FROM api_usage_logs WHERE is_probe=1").Scan(&n); err != nil || n != 10 {
		t.Fatal(n, err)
	}
	if _, err := r.RecordUsage(t.Context(), repo.UsageLog{Provider: "deepgram", AudioSeconds: 6}); err != nil {
		t.Fatal(err)
	}
	vault.Set(secrets.ProviderCloudASR, "")
	services, err := srv.usageServices(t.Context())
	if err != nil || services["cloud_asr"].Configured || services["cloud_asr"].AudioSeconds != 6 || !services["local_llm"].Configured || len(services) < 8 {
		t.Fatal(services, err)
	}
}

func TestPortalDoesNotImplyCredentialFailure(t *testing.T) {
	for _, code := range []int{302, 307, 511} {
		var p probeResult
		p.classify(code, nil, true)
		if p.OK || p.Authenticated != nil || p.ErrorCode != "network_login_required" {
			t.Fatal(p)
		}
	}
}
