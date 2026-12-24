package server

import (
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
