package secrets

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestContentCredentialsIsolateProvidersAndRejectReaddedKeys(t *testing.T) {
	vault := NewVault()
	siliconFlow := "fixture-shared-key"
	cloudASR := "fixture-asr-key"
	vault.Apply(Patch{SiliconFlow: &siliconFlow, CloudASR: &cloudASR})
	ocr, guardOCR := vault.CaptureOCRCredentials()
	asr, guardASR := vault.CaptureCloudASRCredential()
	embedding, guardEmbedding := vault.CaptureEmbeddingCredentials()
	if ocr.SiliconFlow != siliconFlow || asr != cloudASR || len(embedding) != 1 || embedding[0].APIKey != siliconFlow {
		t.Fatal("the captured capabilities do not match the effective routes")
	}
	calls := 0
	commit := func() error { calls++; return nil }
	vault.Set(ProviderCanvasToken, "fixture-canvas-key")
	for _, guard := range []func(func() error) error{guardOCR, guardASR, guardEmbedding} {
		if err := guard(commit); err != nil {
			t.Fatal(err)
		}
	}
	removed := ""
	vault.Apply(Patch{SiliconFlow: &removed})
	vault.Apply(Patch{SiliconFlow: &siliconFlow})
	if err := guardOCR(commit); !errors.Is(err, ErrOCRCredentialsChanged) {
		t.Fatalf("OCR stale commit: %v", err)
	}
	if err := guardEmbedding(commit); !errors.Is(err, ErrEmbeddingCredentialsChanged) {
		t.Fatalf("embedding stale commit: %v", err)
	}
	if err := guardASR(commit); err != nil {
		t.Fatalf("OCR/embedding change invalidated independent ASR: %v", err)
	}
	vault.Apply(Patch{CloudASR: &removed})
	vault.Apply(Patch{CloudASR: &cloudASR})
	if err := guardASR(commit); !errors.Is(err, ErrASRCredentialsChanged) {
		t.Fatalf("ASR stale commit: %v", err)
	}
	if calls != 4 {
		t.Fatalf("%d commits, expected only the four current snapshots", calls)
	}
}

func TestBailianASRCredentialRevocationCancelsCurrentStream(t *testing.T) {
	vault := NewVault()
	cloudKey, visionKey, bailianKey := "fixture-deepgram", "fixture-vision", "sk-bailian-fixture-only"
	vault.Apply(Patch{CloudASR: &cloudKey, Vision: &visionKey, BailianASR: &bailianKey})
	if creds, guard := vault.CaptureBailianASRCredentials(); creds.Configured() || guard != nil {
		t.Fatal("Bailian must have a workspace before starting a stream")
	}
	workspace := "llm-fixture-workspace"
	vault.Apply(Patch{BailianASRWorkspace: &workspace})
	credentials, guard := vault.CaptureBailianASRCredentials()
	if !credentials.Configured() || credentials.APIKey != bailianKey || credentials.Workspace != workspace || credentials.Region != DefaultBailianASRRegion {
		t.Fatal("Bailian snapshot is missing configured values")
	}
	status, err := json.Marshal(vault.Status())
	if err != nil || strings.Contains(string(status), bailianKey) {
		t.Fatal("Bailian status must never serialize the secret")
	}
	vault.Set(ProviderVision, "fixture-other-vision")
	select {
	case <-credentials.Done:
		t.Fatal("unrelated credentials interrupted the stream")
	default:
	}
	commit := func() error { return nil }
	if err := guard(commit); err != nil {
		t.Fatal(err)
	}
	removed := ""
	vault.Apply(Patch{BailianASR: &removed})
	select {
	case <-credentials.Done:
	default:
		t.Fatal("revocation must immediately cancel the stream")
	}
	vault.Apply(Patch{BailianASR: &bailianKey})
	if err := guard(commit); !errors.Is(err, ErrBailianASRCredentialsChanged) {
		t.Fatalf("re-adding the key admitted a stale commit: %v", err)
	}
	restored, restoredGuard := vault.CaptureBailianASRCredentials()
	invalidWorkspace := "https://example.invalid"
	vault.Apply(Patch{BailianASRWorkspace: &invalidWorkspace})
	if err := restoredGuard(commit); err != nil {
		t.Fatalf("invalid workspace was applied: %v", err)
	}
	nextRegion := "ap-southeast-1"
	vault.Apply(Patch{BailianASRRegion: &nextRegion})
	select {
	case <-restored.Done:
	default:
		t.Fatal("changing the provider endpoint must cancel the stream")
	}
	if current, _ := vault.CaptureCloudASRCredential(); current != cloudKey {
		t.Fatal("independent Deepgram credential was removed")
	}
}

func TestBailianInheritedCredentialsRespectSourceAndRevocation(t *testing.T) {
	v := NewVault()
	shared, empty, other := "fixture-shared", "", "fixture-new"
	v.Apply(Patch{Vision: &shared})
	inherited, guard := v.CaptureBailianASRCredentials()
	if !v.Status().BailianASRReusingVision || v.Status().BailianASRWorkspace != "default" || !inherited.Configured() || inherited.Workspace != "default" || inherited.Region != "cn-beijing" || inherited.APIKey != shared {
		t.Fatal("no inherited route")
	}
	v.Apply(Patch{Vision: &other})
	select {
	case <-inherited.Done:
	default:
		t.Fatal("stale route not canceled")
	}
	if guard(func() error { return nil }) == nil {
		t.Fatal("stale result")
	}
	ws := "explicit"
	v.Apply(Patch{BailianASR: &other, BailianASRWorkspace: &ws})
	explicit, _ := v.CaptureBailianASRCredentials()
	v.Apply(Patch{Vision: &empty})
	current, _ := v.CaptureBailianASRCredentials()
	if current != explicit || !current.Configured() {
		t.Fatal("explicit key linked by value")
	}
	v.Apply(Patch{Vision: &shared})
	v.Apply(Patch{BailianASR: &empty})
	if v.Status().BailianASRConfigured || !v.Status().Vision {
		t.Fatal("revocation fell through")
	}
}
