package server

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestLiveASRFiltersOnlyNearDigitalSilence(t *testing.T) {
	var registry liveASRRegistry
	take := &liveASRTake{start: 1000}
	registry.sent(take, make([]byte, 3200))
	if !registry.isSilent(take, 1000, 0, false) || !registry.isSilent(take, 1000, 1100, true) {
		t.Fatal("known near-digital silence should not produce a caption")
	}
	registry.sent(take, bytes.Repeat([]byte{30, 0, 226, 255}, 800))
	if registry.isSilent(take, 1000, 1200, true) || registry.isSilent(take, 1100, 0, false) ||
		registry.isSilent(take, 900, 1200, true) {
		t.Fatal("audible or unobserved audio must not be discarded")
	}
}

func TestLiveASRCorrectionsRequireUnambiguousCourseAliases(t *testing.T) {
	terms := []repo.GlossaryTerm{
		{TermEn: "Hessian", TermZh: "海森矩阵", PhoneticHint: "Hesian|海深矩阵|common"},
		{TermEn: "Jacobian", PhoneticHint: "common|Jacobi Ann"},
		{TermEn: "Jacobi", PhoneticHint: "Jacoby"},
	}
	correct := glossaryCorrection(terms)
	input := "常见的海深矩阵与Hesian有关，Hesiander stays; common Jacobi Ann and Jacoby test hessian."
	want := "常见的海森矩阵与Hessian有关，Hesiander stays; common Jacobian and Jacobi test Hessian."
	if got := correct(input); got != want {
		t.Fatalf("correction = %q; want %q", got, want)
	}
	// The cloud receives canonical words, not the known misrecognitions.
	got := bailianHotwords(terms)
	wantWords := []asr.BailianHotword{{Text: "Hessian", Lang: "en", Weight: 4}, {Text: "海森矩阵", Lang: "zh", Weight: 4},
		{Text: "Jacobian", Lang: "en", Weight: 4}, {Text: "Jacobi", Lang: "en", Weight: 4}}
	if !reflect.DeepEqual(got, wantWords) {
		t.Fatalf("hotwords = %#v, want %#v", got, wantWords)
	}
}
