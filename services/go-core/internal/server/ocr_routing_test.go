package server

import (
	"context"
	"encoding/json"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"path/filepath"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func TestOCRBreakerIsolatesModelsAndNeverForwardsOpenKey(t *testing.T) {
	t.Setenv("LECTURE_LENS_SILICONFLOW_OCR_MODEL", "")
	v := secrets.NewVault()
	vision := "token-3"
	ds, sf, model := "token-1", "token-2", "vision-primary"
	v.Apply(secrets.Patch{DeepSeek: &ds, Vision: &vision, SiliconFlow: &sf, DeepSeekOCRModel: &model})
	s := New(Dependencies{Vault: v, DataDir: t.TempDir()})
	for range 2 {
		call := s.captureOCRRequest()
		if call.headers["X-DeepSeek-Api-Key"] != "" || call.headers["X-Vision-Api-Key"] != vision || call.headers["X-SiliconFlow-Api-Key"] != sf {
			t.Fatal("lost OCR credentials")
		}
		call.finish(map[string]int{"qwen:" + secrets.DefaultDashScopeOCRModel: 401, "siliconflow:Qwen/Qwen3-VL-8B-Instruct": 429, "siliconflow:deepseek-ai/DeepSeek-OCR": 200}, nil)
	}
	call := s.captureOCRRequest()
	defer call.finish(nil, nil)
	if call.headers["X-DeepSeek-Api-Key"] != "" || call.headers["X-Vision-Api-Key"] != "" || call.headers["X-SiliconFlow-Ocr-Model"] != "deepseek-ai/DeepSeek-OCR" {
		t.Fatal("did not skip failed models")
	}
	open := 0
	for _, health := range s.routeHealth() {
		if health.State == "open" {
			if health.Capability != "ocr" {
				t.Fatal("OCR opened unrelated capability")
			}
			open++
		}
	}
	if open != 2 {
		t.Fatal(open)
	}
}

func TestLegacyDeepSeekOnlyHasNoCloudOCR(t *testing.T) {
	v := secrets.NewVault()
	v.Set(secrets.ProviderDeepSeek, "fixture")
	s := New(Dependencies{Vault: v, DataDir: t.TempDir()})
	if len(s.captureOCRRequest().headers) != 0 || len(v.Status().OCRChain) != 0 {
		t.Fatal("legacy chat route exposed as OCR")
	}
}

func TestOCRBadPageDoesNotDisableRoute(t *testing.T) {
	v := secrets.NewVault()
	v.Set(secrets.ProviderVision, "fixture")
	s := New(Dependencies{Vault: v, DataDir: t.TempDir()})
	id := "qwen:" + secrets.DefaultDashScopeOCRModel
	for range 3 {
		s.captureOCRRequest().finish(map[string]int{id: 400}, nil)
	}
	call := s.captureOCRRequest()
	if call.headers["X-Vision-Api-Key"] == "" {
		t.Fatal("bad page disabled route")
	}
	call.finish(map[string]int{id: 404}, map[string]bool{id: true})
	if len(s.captureOCRRequest().headers) != 0 {
		t.Fatal("route not cooled")
	}
}

func TestOCRDispatchIsolatedAttempts(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "ocr.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	v := secrets.NewVault()
	sf, qw, mode, proxy := "fixture-s", "fixture-v", "custom", "http://127.0.0.1:19777"
	v.Apply(secrets.Patch{SiliconFlow: &sf, Vision: &qw, ProxyMode: &mode, ProxyURL: &proxy})
	t.Setenv("LECTURE_LENS_SILICONFLOW_OCR_MODEL", "")
	calls := 0
	worker := documentWorkerFunc(func(ctx context.Context, path string, in any, h map[string]string, out any) error {
		calls++
		if h["X-Ocr-Single"] != "1" || h["X-Proxy-Url"] != proxy || (h["X-Vision-Api-Key"] == "") == (h["X-SiliconFlow-Api-Key"] == "") {
			t.Fatal("unexpected credentials or proxy")
		}
		var raw string
		switch calls {
		case 1:
			raw = `{"attempts_usage":[{"status":"invalid_response","http_status":200,"prompt_tokens":10,"cache_hit_tokens":3,"latency_ms":501}]}`
		case 2:
			raw = `{"attempts_usage":[{"status":"http_401","http_status":401,"usage_missing":true}]}`
		case 3:
			if h["X-Vision-Api-Key"] != qw {
				t.Fatal("lost fallback")
			}
			raw = `{"ocr_markdown":"good","usage":{"prompt_tokens":7},"attempts_usage":[{"status":"ok","http_status":200,"prompt_tokens":7}]}`
		default:
			t.Fatal("unexpected dispatch")
		}
		return json.Unmarshal([]byte(raw), out)
	})
	r := repo.New(store)
	api := New(Dependencies{Store: store, Repo: r, Vault: v, DocWorker: worker})
	res, err := api.runOCR(t.Context(), api.captureOCRRequest(), "/v1/ocr/image", nil, repo.Document{}, "")
	if err != nil || res.OCRMarkdown != "good" || calls != 3 {
		t.Fatal(err, calls)
	}
	totals, err := r.GetUsageSummary(t.Context(), "")
	if err != nil || len(totals.Recent) != 3 || totals.AllTime.PromptTokens != 17 || totals.AllTime.CacheHitTokens != 3 {
		t.Fatal(err, totals)
	}
	ids := map[string]bool{}
	for _, row := range totals.Recent {
		if row.AttemptID == "" || ids[row.AttemptID] {
			t.Fatal(row)
		}
		ids[row.AttemptID] = true
	}
	req := api.captureOCRRequest()
	v.Set(secrets.ProviderVision, "renewed")
	if _, err := api.runOCR(t.Context(), req, "/v1/ocr/image", nil, repo.Document{}, ""); err == nil || calls != 3 {
		t.Fatal("sent stale credentials")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := api.runOCR(ctx, api.captureOCRRequest(), "/v1/ocr/image", nil, repo.Document{}, ""); err == nil || calls != 3 {
		t.Fatal("sent cancelled attempt")
	}
}
