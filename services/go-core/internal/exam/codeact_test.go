package exam

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
)

type gradingWorkerPosterFunc func(context.Context, string, any, any) error

func (f gradingWorkerPosterFunc) PostJSON(ctx context.Context, path string, payload, out any) error {
	return f(ctx, path, payload, out)
}

func TestCodeActAllowsWorkerToReturnWithinItsSandboxBudget(t *testing.T) {
	sandbox := agent.NewWorkerSandbox(gradingWorkerPosterFunc(func(ctx context.Context, _ string, payload, out any) error {
		allowed := time.Duration(payload.(map[string]any)["timeout_sec"].(float64) * float64(time.Second))
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) < allowed+time.Second {
			t.Errorf("grading deadline does not allow the Worker its %s sandbox budget plus transport time", allowed)
		}
		*out.(*agent.SandboxResult) = agent.SandboxResult{Passed: true, Stdout: `{"matched":true}`}
		return nil
	}))
	engine := (&Engine{}).WithGradingSandbox(sandbox)
	if got := engine.verifyGradingArithmetic(context.Background(), &MockQuestion{QuestionType: "calculation"},
		&MockRubric{AnswerSummary: "6/5"}, "1.2"); got != codeActMatched {
		t.Fatalf("slow but bounded arithmetic check = %q, want %q", got, codeActMatched)
	}
}

func TestCodeActCompilesOnlyBoundedScalarArithmetic(t *testing.T) {
	for expr, want := range map[string]string{
		"0.5":          `Fraction("0.5")`,
		"-(2+1)/3.0":   `((-(Fraction("2") + Fraction("1"))) / Fraction("3.0"))`,
		".5 + 1.25e-1": `(Fraction(".5") + Fraction("1.25e-1"))`,
	} {
		if got, ok := compileScalar(expr); !ok || got != want {
			t.Errorf("compileScalar(%q) = %q, %t; want %q", expr, got, ok, want)
		}
	}
	for _, expr := range []string{"", "x + 1", "1 m", "2 ** 3", "1 << 2", "1 /* 2 */", "1 // 2",
		"1, 2", "3 = 3", "1e999", "0x10", "7 % 2", strings.Repeat("1", 129)} {
		if _, ok := compileScalar(expr); ok {
			t.Errorf("unsupported expression compiled: %q", expr)
		}
	}
}

func TestFinalScalarFormats(t *testing.T) {
	var code string
	engine := (&Engine{}).WithGradingSandbox(agent.NewWorkerSandbox(gradingWorkerPosterFunc(func(ctx context.Context, _ string, payload, out any) error {
		code = payload.(map[string]any)["code"].(string)
		*out.(*agent.SandboxResult) = agent.SandboxResult{Passed: true, Stdout: `{"matched":true}`}
		return nil
	})))
	q := &MockQuestion{QuestionType: "calculation"}
	for _, pair := range [][2]string{{"0.5", `\frac{1}{2}`}, {"1/2", "推导过程\n50%"}, {"1 m", "答案：1 m"}, {"0.5", "50\\%"}} {
		code = ""
		if got := engine.verifyGradingArithmetic(t.Context(), q, &MockRubric{AnswerSummary: pair[0]}, pair[1]); got != codeActMatched || strings.Contains(code, "\\frac") || strings.Contains(code, "%") || strings.Contains(pair[1], "%") && !strings.Contains(code, `Fraction("100")`) {
			t.Errorf("%q %v %s", pair, got, code)
		}
	}
	for _, answer := range []string{"1 2", "1\n2", "1 kg", "1 or 2", "50%%", `\frac{1}{2}3`, "1 plus 2"} {
		if got := engine.verifyGradingArithmetic(t.Context(), q, &MockRubric{AnswerSummary: "1"}, answer); got != codeActNotApplicable {
			t.Errorf("accepted ambiguous %q", answer)
		}
	}
	strict := &MockQuestion{QuestionType: "calculation", PromptEn: "Exact answer required. No rounding."}
	flexible := &MockRubric{StepsBilingual: []string{"Accept values within a tolerance of 0.01."}, AnswerSummary: "1"}
	engine.verifyGradingArithmetic(t.Context(), strict, flexible, "1.001")
	if !isExactFinalAnswerRubric(strict, flexible) || strings.Contains(code, "<=") {
		t.Fatalf("explicit exact constraint relaxed: %s", code)
	}
	for _, step := range []string{"Accept values within a tolerance of 0.01.", "exact answer required", "tolerance of 1%", "do not use a tolerance of 0.01."} {
		engine.verifyGradingArithmetic(t.Context(), q, &MockRubric{AnswerSummary: "1", StepsBilingual: []string{step}}, "1.001")
		if strings.Contains(code, "<=") != strings.HasPrefix(step, "Accept") {
			t.Errorf("%s: %s", step, code)
		}
	}
}
