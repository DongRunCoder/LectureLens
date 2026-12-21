package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

func TestTrajectoryOrdering(t *testing.T) {
	want := []string{"hybrid_search", "run_python_verify"}
	if !toolMatch(want, want) || toolMatch(want, []string{"run_python_verify", "hybrid_search"}) || toolMatch(want, append(want, "run_python_verify")) {
		t.Fatal("wrong order or repeated tool accepted")
	}
}

type scalarSandbox struct{}

func (scalarSandbox) ExecutePython(ctx context.Context, code string) (agent.SandboxResult, error) {
	return agent.SandboxResult{Passed: true, Stdout: fmt.Sprintf(`{"matched":%t,"result":"4"}`, !strings.Contains(code, "5"))}, nil
}

func TestGoldenReplayAndOTel(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	c, err := r.CreateCourse(ctx, "M101", "math", "")
	if err != nil {
		t.Fatal(err)
	}
	sk, _ := skills.NewRegistry(t.TempDir())
	tr := trace.NewTracer(store)
	v := secrets.NewVault()
	v.Set(secrets.ProviderDeepSeek, "sk-thisshouldstayprivate")
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []llm.ChatMessage }
		json.NewDecoder(r.Body).Decode(&req)
		sys := req.Messages[0].Content
		result := "4"
		if strings.Contains(sys, "regression") {
			result = "5"
		}
		if strings.Contains(sys, "Judge") {
			result = `{"passed":true}`
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": llm.ChatMessage{Content: result}}}, "usage": map[string]int{"prompt_tokens": 80, "completion_tokens": 20, "prompt_cache_hit_tokens": 40}})
	}))
	defer model.Close()
	h := NewHarness(store, llm.NewDeepSeekClient(model.URL, r), sk, scalarSandbox{}, tr)
	ar := tr.StartRun(ctx, "qa", c.ID, c.SkillID, "Explain vectors")
	ar.Finish(ctx, "ok", "A vector has direction.")
	a, err := h.AddGolden(ctx, GoldenInput{TraceID: ar.ID()}, v)
	if err != nil || a.CourseID != c.ID || a.Expected != "A vector has direction." {
		t.Fatal(a, err)
	}
	if _, err = h.AddGolden(ctx, GoldenInput{CourseID: "other", TraceID: ar.ID()}, v); err == nil {
		t.Fatal("mismatched source")
	}
	if err = h.DeleteGolden(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	spec := GoldenInput{CourseID: c.ID, Input: json.RawMessage(`"Calculate 2+2"`), Expected: "4"}
	if _, err = h.AddGolden(ctx, spec, v); err != nil {
		t.Fatal(err)
	}
	base := sk.Resolve(c.SkillID)
	candidate := base
	candidate.Instructions += "\nregression"
	cmp, err := h.CompareGolden(ctx, base, candidate, v)
	if err != nil {
		t.Fatal(err)
	}
	if !cmp.RunA.Cases[0].Passed || cmp.RunB.Cases[0].Passed || cmp.Changes[0].Change != "pass -> fail" || cmp.RunA.Trajectory.CacheHitRatio != .5 || cmp.RunA.TotalCost <= 0 {
		t.Fatal(cmp)
	}
	again, err := h.CompareRuns(ctx, cmp.RunA.ID, cmp.RunB.ID)
	if err != nil || again.RunA.Trajectory.AverageTokens == 0 {
		t.Fatal(again, err)
	}
	for _, id := range []string{ar.ID(), cmp.RunB.ID} {
		blob, err := h.OTel(ctx, id)
		raw := encode(blob)
		if err != nil || !strings.Contains(raw, "resourceSpans") || !strings.Contains(raw, "startTimeUnixNano") || strings.Contains(raw, "sk-thisshouldstayprivate") {
			t.Fatal(raw, err)
		}
	}
}
