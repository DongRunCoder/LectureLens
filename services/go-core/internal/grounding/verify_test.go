package grounding

import (
	"encoding/json"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestClaimsRequireCompleteUnambiguousCitations(t *testing.T) {
	const slide = "[Slide 4 · Notes.pdf]"
	const audio = "[录音 01:22 · Review]"
	hits := []repo.KnowledgeHit{
		{SourceID: "slide-4", Kind: "slide", Citation: slide, Snippet: "Use the sample mean."},
		{SourceID: "segment", Kind: "transcript", Citation: audio, Snippet: "Check for outliers."},
	}
	for _, tc := range []struct {
		name, draft string
		claims      int
	}{
		{"different sources", "使用样本均值 " + slide + "。检查离群点 " + audio + "。", 2},
		{"consecutive references", "请对照课件和录音 " + slide + " " + audio + "。", 1},
		{"unreferenced trailing claim", "使用样本均值 " + slide + "。这也适用于所有异常值。", 0},
		{"abbreviated reference", "使用样本均值 [Slide 4]。", 0},
		{"no substantive claim", slide, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims, _ := collectClaims(tc.draft, hits)
			if len(claims) != tc.claims {
				t.Fatalf("claims=%+v, want %d claims", claims, tc.claims)
			}
		})
	}
	anotherPage := repo.KnowledgeHit{SourceID: "another", Kind: "slide", Citation: slide, Snippet: "Use the sample mean."}
	if claims, _ := collectClaims("使用样本均值 "+slide, append(hits, anotherPage)); len(claims) != 0 {
		t.Fatalf("ambiguous label resolved to %+v", claims)
	}
}

func TestVerifierMustSupplyVerbatimEvidenceForEachClaim(t *testing.T) {
	const slide = "[Slide 4 · Notes.pdf]"
	const passage = "The kinetic coefficient is 0.4. The static coefficient is 0.9."
	hits := []repo.KnowledgeHit{{SourceID: "slide-4", Kind: "slide", Citation: slide, Snippet: passage}}
	for _, tc := range []struct {
		name, claim, quote string
		supported, want    bool
	}{
		{"supported literal", "动摩擦系数是０．４。", "The kinetic coefficient is 0.4.", true, true},
		{"quoted value from wrong clause", "动摩擦系数是0.9。", "The kinetic coefficient is 0.4.", true, false},
		{"contradiction with same source values", "动摩擦系数是0.9，静摩擦系数是0.4。", passage, false, false},
		{"invented quotation", "动摩擦系数是0.9。", "The kinetic coefficient is 0.9.", true, false},
		{"only topic overlap", "动摩擦系数是0.4。", "coefficient", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims, _ := collectClaims(tc.claim+" "+slide, hits)
			wire, _ := json.Marshal(map[string]any{"checks": []map[string]any{{
				"id": 1, "supported": tc.supported, "quotes": map[string]string{slide: tc.quote},
			}}})
			if got := validVerdicts(string(wire), claims); got != tc.want {
				t.Fatalf("validVerdicts=%t, want %t", got, tc.want)
			}
			if validVerdicts(`{"checks":[]}`, claims) {
				t.Fatal("missing decision must reject the draft")
			}
		})
	}
}
