package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
)

func TestMathSkillUsesTrustedWorkerForExplicitCalculation(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "math.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	course, err := r.CreateCourseWithSkill(ctx, "MATH1", "Calculus", "", "math-proof-calculus")
	if err != nil {
		t.Fatal(err)
	}
	reg, err := skills.NewRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	sandbox := &fakeSandbox{fn: func(code string, _ int) SandboxResult {
		if !strings.Contains(code, "value = (x ** 2)") || !strings.Contains(code, "sp.diff") {
			t.Errorf("derivative must be computed by a fixed Worker operation: %s", code)
		}
		return SandboxResult{Passed: true, Stdout: `{"result":"6"}`}
	}}
	a := NewRAGAgent(r, rag.NewEngine(store, r, nil), nil, reg, nil, sandbox)
	req := AskRequest{CourseID: course.ID, Question: "求 x² 在 x=3 时的导数"}
	got, err := a.Ask(ctx, req)
	if err != nil || got.GeneratedAI || sandbox.calls != 1 || !strings.Contains(got.AnswerZh, "验算结果") || !strings.Contains(got.AnswerZh, "6") {
		t.Fatalf("expected local verified result, calls=%d, response=%+v, error=%v", sandbox.calls, got, err)
	}

	sandbox.fn = func(string, int) SandboxResult {
		return SandboxResult{Passed: true, Stdout: "OK"}
	}
	got, err = a.Ask(ctx, req)
	if err != nil || got.GeneratedAI || sandbox.calls != 2 || strings.Contains(got.AnswerZh, "验算结果") ||
		!strings.Contains(got.AnswerZh, "未能完成") {
		t.Fatalf("unexpected unverified result, calls=%d, response=%+v, error=%v", sandbox.calls, got, err)
	}

	var cloudCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		cloudCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{
			map[string]any{"message": llm.ChatMessage{Role: "assistant", Content: "答案：七。"}},
		}})
	}))
	defer upstream.Close()
	a = NewRAGAgent(r, rag.NewEngine(store, r, nil), llm.NewDeepSeekClient(upstream.URL, nil), reg, nil, nil)
	req.DeepSeekKey = "fake"
	for _, question := range []string{"求 x² 在 x=3 时的导数", "计算 sin(x) 的积分", "What is the inverse of this matrix?"} {
		req.Question = question
		got, err = a.Ask(ctx, req)
		if err != nil || got.GeneratedAI || !strings.Contains(got.AnswerZh, "未能完成") || cloudCalls.Load() != 0 {
			t.Fatalf("required calculation without Worker should fall back: %+v, %v", got, err)
		}
	}
	req.Question = "这项方法起什么作用？"
	got, err = a.Ask(ctx, req)
	if err != nil || got.GeneratedAI || strings.Contains(got.AnswerZh, "答案：七") ||
		!strings.Contains(got.AnswerZh, "未能完成") || cloudCalls.Load() != 1 {
		t.Fatalf("unexpected numerical claim should be withheld: %+v, %v", got, err)
	}
}

func TestSocraticMathRevealUsesWorkerWithoutUsingStaleProblem(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "tutor-math.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	repository := repo.New(store)
	registry, err := skills.NewRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = registry.SaveCustom(skills.Skill{
		ID: "custom-no-worker", Name: "Math without Worker", VerifierRequired: true, AllowedTools: []string{"hybrid_search"},
		Instructions: "Explain math concepts, withhold results without independent verification.",
	})
	if err != nil {
		t.Fatal(err)
	}
	var cloudCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		cloudCalls.Add(1)
		http.Error(w, "unexpected model call", http.StatusBadRequest)
	}))
	defer provider.Close()
	const problem = "求 x² 在 x=3 时的导数"
	for _, tc := range []struct {
		name, mode, skill, message string
		earlier                    []string
		reveal, wantCheck          bool
	}{
		{name: "revealed calculation", message: problem, reveal: true, wantCheck: true},
		{name: "direct calculation", mode: "direct", message: problem, wantCheck: true},
		{name: "same problem after hint", earlier: []string{problem}, message: "给我答案", reveal: true, wantCheck: true},
		{name: "correction needs full problem", earlier: []string{problem, "更正，改成三次方"}, message: "给我答案", reveal: true},
		{name: "forbidden Worker", skill: "custom-no-worker", message: problem, reveal: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.skill == "" {
				tc.skill = "math-proof-calculus"
			}
			course, err := repository.CreateCourseWithSkill(ctx, tc.name, "Calculus", "", tc.skill)
			if err != nil {
				t.Fatal(err)
			}
			sandbox := &fakeSandbox{fn: func(code string, _ int) SandboxResult {
				if !strings.Contains(code, "sp.diff") || !strings.Contains(code, "value.subs(x, sp.Rational(\"3\"))") {
					t.Errorf("Worker received a different calculation: %q", code)
				}
				return SandboxResult{Passed: true, Stdout: `{"result":"6"}`}
			}}
			client := llm.NewDeepSeekClient(provider.URL, nil)
			tutor := NewSocraticTutor(store, repository, nil, nil, client, registry, nil, NewVerifierAgent(repository, client, nil, sandbox))
			session, err := tutor.CreateSession(ctx, course.ID, "", "Differentiation", tc.mode)
			if err != nil {
				t.Fatal(err)
			}
			for _, message := range tc.earlier {
				turn, err := tutor.SendTurn(ctx, TutorTurnRequest{SessionID: session.ID, Message: message, DeepSeekKey: "fixture"})
				if err != nil || turn.GeneratedAI || sandbox.calls != 0 || strings.Contains(turn.ReplyMessage.Content, "验算结果") {
					t.Fatalf("Socratic hint should leave the calculation to the student: %q, checks=%d, err=%v", turn.ReplyMessage.Content, sandbox.calls, err)
				}
			}
			turn, err := tutor.SendTurn(ctx, TutorTurnRequest{
				SessionID: session.ID, Message: tc.message, RequestReveal: tc.reveal, DeepSeekKey: "fixture",
			})
			if err != nil || turn.GeneratedAI || (sandbox.calls == 1) != tc.wantCheck ||
				(tc.wantCheck && turn.ReplyMessage.Content != "CodeAct 验算结果：6。") ||
				(!tc.wantCheck && !strings.Contains(turn.ReplyMessage.Content, "暂未能独立验算")) {
				t.Fatalf("unexpected reveal: %q, checks=%d, err=%v", turn.ReplyMessage.Content, sandbox.calls, err)
			}
		})
	}
	if calls := cloudCalls.Load(); calls != 0 {
		t.Fatalf("guarded calculation reached the model %d times", calls)
	}
}

func TestQuestionVerifierDoesNotTreatSuccessfulScriptAsProof(t *testing.T) {
	sandbox := &fakeSandbox{fn: func(string, int) SandboxResult {
		return SandboxResult{Passed: true, Stdout: "Hello"}
	}}
	v := NewVerifierAgent(nil, nil, nil, sandbox)
	report, err := v.VerifyQuestionWithCodeAct(context.Background(), QuestionVerifyRequest{
		Prompt: "Calculate 2+2", ReferenceAnswer: "5", VerifyPython: "print('Hello')",
	})
	if err != nil || report.Verified {
		t.Fatalf("successful unrelated script was treated as proof: %+v, %v", report, err)
	}
}
