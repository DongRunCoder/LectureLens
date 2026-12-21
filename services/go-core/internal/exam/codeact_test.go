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
