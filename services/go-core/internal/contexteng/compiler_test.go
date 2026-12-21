package contexteng

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestStablePrefixAndCompaction(t *testing.T) {
	tools := []ToolDef{{Function: ToolFunctionDef{Name: "z"}}, {Function: ToolFunctionDef{Name: "a"}}}
	original := []Message{{Role: "system", Content: "guardrails"}, {Role: "user", Content: "Course & Memory Context JSON:\n" + `{"course_evidence":[{"citation":"[Slide 4]"},{"snippet":"` + strings.Repeat("x", 60000) + `"}],"cognitive_memory":["Use SI"]}`}, {Role: "assistant", Content: strings.Repeat("$x+y$ ", 10000)}, {Role: "user", Content: "latest"}}
	msgs, sorted, b, err := Compile("socratic_tutor", original, tools, 900, 0)
	if err != nil || sorted[0].Function.Name != "a" || tools[0].Function.Name != "z" || msgs[0].Content != "guardrails" || msgs[len(msgs)-1].Content != "latest" || b.Clipped < 2 || b.System+b.Memory+b.History+b.Evidence+b.Output > b.Limit || b.Memory == 0 || b.Evidence == 0 {
		t.Fatal(err, b)
	}
	if !strings.Contains(msgs[1].Content, "[Slide 4]") || !json.Valid([]byte(strings.SplitN(msgs[1].Content, "\n", 2)[1])) || strings.Contains(msgs[2].Content, "$") {
		t.Fatal("invalid compaction")
	}
	again, _, _, _ := Compile("socratic_tutor", original, sorted, 900, 0)
	if !reflect.DeepEqual(again, msgs) {
		t.Fatal("unstable")
	}
	if _, _, _, e := Compile("repair", []Message{{Role: "system", Content: strings.Repeat("X", 10000)}}, nil, 80, 1024); e == nil {
		t.Fatal("lost guard")
	}
}

func TestLocalBudgetReclaimsStructuredEvidenceBeforeRejecting(t *testing.T) {
	src := []Message{{Role: "system", Content: "protect"}, {Role: "user", Content: `{"question":"` + strings.Repeat("q", 640) + `","evidence":["first","` + strings.Repeat("y", 315) + `"]}`}}
	msgs, _, b, err := Compile("grounded_qa", src, nil, 120, 1024)
	if err != nil || b.Clipped != 1 || !strings.Contains(msgs[1].Content, "first") || strings.Contains(msgs[1].Content, "yyy") {
		t.Fatal(msgs, b, err)
	}
}

func TestToolPreservesRankedHit(t *testing.T) {
	s := SanitizeToolOutput(`{"hits":[{"citation":"[Slide 2]","snippet":"ranked first"},{"snippet":"`+strings.Repeat("z", 300)+`"}]}`, 100)
	if !json.Valid([]byte(s)) || !strings.Contains(s, "ranked first") || len(s) > 100 {
		t.Fatal(s)
	}
}

func TestToolOutput(t *testing.T) {
	s := SanitizeToolOutput("noise\x00"+strings.Repeat("x", 20000)+"[Slide 32] [01:12]", 128)
	if len(s) > 128 || !strings.Contains(s, "[Slide 32]") || !strings.Contains(s, "[01:12]") || strings.Contains(s, "\x00") {
		t.Fatal(s)
	}
}
