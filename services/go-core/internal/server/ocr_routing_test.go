package server

import (
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func TestOCRBreakerIsolatesModelsAndNeverForwardsOpenKey(t *testing.T) {
	t.Setenv("LECTURE_LENS_SILICONFLOW_OCR_MODEL", "")
	v := secrets.NewVault()
	ds, sf, model := "token-1", "token-2", "vision-primary"
	v.Apply(secrets.Patch{DeepSeek: &ds, SiliconFlow: &sf, DeepSeekOCRModel: &model})
	s := New(Dependencies{Vault: v, DataDir: t.TempDir()})
	for range 2 {
		call := s.captureOCRRequest()
		if call.headers["X-DeepSeek-Api-Key"] != ds || call.headers["X-SiliconFlow-Api-Key"] != sf {
			t.Fatal("lost OCR credentials")
		}
		call.finish(map[string]int{"deepseek:vision-primary": 401, "siliconflow:Qwen/Qwen3-VL-8B-Instruct": 429, "siliconflow:deepseek-ai/DeepSeek-OCR": 200})
	}
	call := s.captureOCRRequest()
	defer call.finish(nil)
	if call.headers["X-DeepSeek-Api-Key"] != "" || call.headers["X-SiliconFlow-Ocr-Model"] != "deepseek-ai/DeepSeek-OCR" {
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
