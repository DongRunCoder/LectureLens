package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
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

func TestVerifierAgentRefinesOnSandboxFailure(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "ver.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	r := repo.New(store)
	tr := trace.NewTracer(store)
	sk, _ := skills.NewRegistry(dir)
	course, _ := r.CreateCourseWithSkill(context.Background(), "MATH240", "Calculus", "Fall 2026", "math-proof-calculus")

	// Mock DeepSeek corrects a wrong derivative on retry.
	mockDS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "deepseek-chat",
			"choices": []map[string]any{{
				"message": map[string]any{
					"role":    "assistant",
					"content": `{"reference_answer":"3*x**2","verify_python":"assert 3*2**2 == 12; print('OK')"}`,
				},
			}},
			"usage": map[string]any{"prompt_tokens": 120, "completion_tokens": 40},
		})
	}))
	defer mockDS.Close()

	sb := &fakeSandbox{fn: func(code string, call int) SandboxResult {
		if call == 1 {
			return SandboxResult{Passed: false, ErrorCode: "runtime_error", Stderr: "AssertionError: 2*x != 3*x**2"}
		}
		return SandboxResult{Passed: true, Stdout: "OK"}
	}}

	va := NewVerifierAgent(r, llm.NewDeepSeekClient(mockDS.URL, r), sk, tr, sb)
	rep, err := va.VerifyQuestionWithCodeAct(context.Background(), QuestionVerifyRequest{
		CourseID:        course.ID,
		Prompt:          "Find d/dx of x^3",
		ReferenceAnswer: "2*x",
		VerifyPython:    "assert 2*2 == 12",
		DeepSeekKey:     "sk-mock",
	})
	if err != nil {
		t.Fatalf("VerifyQuestionWithCodeAct failed: %v", err)
	}
	if !rep.Verified || !rep.RefinedByCritic || rep.Retries != 1 || rep.FinalAnswer != "3*x**2" {
		t.Fatalf("expected 1 retry refinement to 3*x**2, got %+v", rep)
	}

	detail, err := tr.GetRunDetail(context.Background(), rep.TraceRunID)
	if err != nil || len(detail.Spans) != 3 {
		t.Fatalf("expected 3 trace spans (fail sandbox + critic llm + pass sandbox), got %d err=%v", len(detail.Spans), err)
	}
}

func TestVerifyStudentQuantitativeAnswerAndDiffCritic(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "ver2.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	r := repo.New(store)
	tr := trace.NewTracer(store)
	sb := &fakeSandbox{fn: func(code string, _ int) SandboxResult {
		return SandboxResult{Passed: true, Stdout: `{"equivalent":true,"method":"sympy_symbolic","detail":"符号化简完全等价"}`}
	}}
	va := NewVerifierAgent(r, nil, nil, tr, sb)

	res, err := va.VerifyStudentQuantitativeAnswer(context.Background(), StudentVerifyRequest{
		ExpectedExpr: "x**2 + 2*x + 1",
		StudentExpr:  "(x + 1)**2",
	})
	if err != nil || !res.Equivalent || !strings.Contains(res.DiagnosticZh, "等价") {
		t.Fatalf("unexpected student verify result: %+v err=%v", res, err)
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
