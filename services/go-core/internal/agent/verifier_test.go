package agent

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

type fakeSandbox struct {
	calls int
	fn    func(code string, call int) SandboxResult
}

func (f *fakeSandbox) ExecutePython(_ context.Context, code string) (SandboxResult, error) {
	f.calls++
	return f.fn(code, f.calls), nil
}

func TestVerifierAgentChecksReferenceAgainstIndependentCalculation(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "ver.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	r := repo.New(store)
	tr := trace.NewTracer(store)
	course, err := r.CreateCourseWithSkill(ctx, "MATH240", "Calculus", "Fall 2026", "math-proof-calculus")
	if err != nil {
		t.Fatal(err)
	}
	sb := &fakeSandbox{fn: func(code string, call int) SandboxResult {
		if !strings.Contains(code, "sp.diff(value, x)") || strings.Contains(code, "assert True") {
			t.Fatalf("expected fixed comparison, got %s", code)
		}
		if call == 1 {
			return SandboxResult{Passed: true, Stdout: `{"matched":false,"result":"3*x**2"}`}
		}
		return SandboxResult{Passed: true, Stdout: `{"matched":true,"result":"3*x**2"}`}
	}}
	va := NewVerifierAgent(r, nil, tr, sb)
	req := QuestionVerifyRequest{CourseID: course.ID, Prompt: "Find d/dx of x^3", ReferenceAnswer: "2*x", VerifyPython: "assert True"}
	wrong, err := va.VerifyQuestionWithCodeAct(ctx, req)
	if err != nil || wrong.Verified || !wrong.Sandbox.Passed {
		t.Fatalf("wrong answer should remain unverified: %+v, %v", wrong, err)
	}
	req.ReferenceAnswer = "3*x**2"
	right, err := va.VerifyQuestionWithCodeAct(ctx, req)
	if err != nil || !right.Verified || sb.calls != 2 {
		t.Fatalf("correct answer should pass independent verification: %+v, %v", right, err)
	}
	detail, err := tr.GetRunDetail(ctx, right.TraceRunID)
	if err != nil || len(detail.Spans) != 1 {
		t.Fatalf("expected one fixed comparison span: %+v, %v", detail, err)
	}
}

func TestVerifyStudentQuantitativeAnswerAndDiffCritic(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "ver2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	r := repo.New(store)
	tr := trace.NewTracer(store)
	sb := &fakeSandbox{fn: func(string, int) SandboxResult {
		return SandboxResult{Passed: true, Stdout: `{"matched":true,"result":"x**2 + 2*x + 1"}`}
	}}
	va := NewVerifierAgent(r, nil, tr, sb)
	res, err := va.VerifyStudentQuantitativeAnswer(context.Background(), StudentVerifyRequest{
		ExpectedExpr: "x**2 + 2*x + 1",
		StudentExpr:  "(x + 1)**2",
	})
	if err != nil || !res.Equivalent || !strings.Contains(res.DiagnosticZh, "等价") {
		t.Fatalf("unexpected student verify result: %+v err=%v", res, err)
	}
	res, err = va.VerifyStudentQuantitativeAnswer(context.Background(), StudentVerifyRequest{
		ExpectedExpr: "1",
		StudentExpr:  "x/x",
	})
	if err != nil || res.Equivalent || res.Method != "unavailable" || sb.calls != 1 {
		t.Fatalf("domain-sensitive expression was treated as equivalent: %+v, %v", res, err)
	}

	course, _ := r.CreateCourse(context.Background(), "CS320", "Algo", "Fall 2026")
	lec, _ := r.CreateLecture(context.Background(), course.ID, "Lec 1", "live")
	segs, _ := r.InsertTranscriptSegments(context.Background(), lec.ID, []repo.TranscriptSegment{
		{StartMS: 0, EndMS: 5000, RawText: "session metrics is symmetric"},
	})
	critic, err := va.CritiqueDiffGuardRepair(context.Background(), course.ID, lec.ID, segs[0].ID, "")
	if err != nil || critic.SegmentID != segs[0].ID || critic.TraceRunID == "" {
		t.Fatalf("unexpected critic report: %+v err=%v", critic, err)
	}
}
