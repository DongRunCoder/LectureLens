package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

type fakeSandbox struct{ attempts atomic.Int32 }

func (s *fakeSandbox) ExecutePython(ctx context.Context, code string) (agent.SandboxResult, error) {
	return agent.SandboxResult{Passed: true, Stdout: fmt.Sprintf(`{"matched":%t,"result":"4"}`, s.attempts.Add(1) > 1)}, nil
}

func waitRun(t *testing.T, e *Engine, id, status string) Run {
	t.Helper()
	for deadline := time.Now().Add(12 * time.Second); time.Now().Before(deadline); {
		r, err := e.Get(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if r.Status != "running" {
			if r.Status != status {
				t.Fatalf("unexpected %+v", r)
			}
			return r
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("still running")
	return Run{}
}

func TestApprovalBudgetAndRewrite(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Messages []llm.ChatMessage
			Model    string
		}
		json.NewDecoder(r.Body).Decode(&in)
		calls.Add(1)
		system, input := in.Messages[0].Content, in.Messages[1].Content
		var output string
		switch {
		case strings.Contains(system, "Planner"):
			output = `{"focus_topics":["graphs"]}`
		case strings.Contains(system, "Retriever"):
			output = `{"queries":["probability"]}`
		case strings.Contains(system, "Author"):
			if !strings.Contains(input, "probability") || !strings.Contains(input, "conditional") || strings.Contains(input, "graphs") || !strings.Contains(input, "independent events") || in.Model != "deepseek-reasoner" {
				t.Errorf("approval not applied %s", input)
			}
			output = `{"question":{"prompt_en":"Calculate 2+2","glossary_hints":["event = 事件"]},"rubric":{"answer_summary":"4","steps_bilingual":["add 相加"]}}`
		case strings.Contains(system, "Verifier"):
			output = `{"passed":true}`
		case strings.Contains(system, "Coach"):
			output = `{"days":["Review probability"],"cheat_sheet":"P(A)"}`
		default:
			t.Error(system)
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": output}}}, "usage": map[string]int{"prompt_tokens": 30, "completion_tokens": 10}})
	}))
	defer upstream.Close()
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "workflow.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	repoDB := repo.New(store)
	course, err := repoDB.CreateCourse(ctx, "CS101", "math", "")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = repoDB.CreateDocumentWithPages(ctx, repo.Document{CourseID: course.ID, DocType: "slides", Title: "events", SHA256: "abc", FilePath: "notes"}, []repo.DocumentPage{{PageNo: 1, RawText: "probability of independent events"}})
	if err != nil {
		t.Fatal(err)
	}
	key := "sk-testworkflowkey"
	v := secrets.NewVault()
	v.Apply(secrets.Patch{DeepSeek: &key})
	sb := &fakeSandbox{}
	e := New(store, llm.NewDeepSeekClient(upstream.URL, repoDB), v, sb)
	plan := Plan{Topics: []string{"probability"}, Notes: "conditional", Types: map[string]int{"calculation": 1}, Days: 1, Count: 1}
	id, err := e.Start(ctx, Request{CourseID: course.ID, Plan: Plan{Count: 1, Days: 1}})
	if err != nil {
		t.Fatal(err)
	}
	r := waitRun(t, e, id, "waiting_approval")
	if r.MaxCalls != 25 || r.MaxCost != .15 || len(r.Steps) != 1 || calls.Load() != 1 {
		t.Fatal(r)
	}
	if !errors.Is(e.Resume(ctx, id), ErrState) {
		t.Fatal("bypassed approval")
	}
	if err = e.Approve(ctx, id, plan); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(e.Approve(ctx, id, plan), ErrState) {
		t.Fatal("double approved")
	}
	r = waitRun(t, e, id, "completed")
	if r.ExamID == "" || sb.attempts.Load() != 2 || r.Calls != int(calls.Load()) || r.Cost <= 0 || r.Cost >= .15 {
		t.Fatal(r)
	}
	exam, err := repoDB.GetMockExam(ctx, r.ExamID)
	if err != nil || !strings.Contains(exam.QuestionsJSON, "probability") {
		t.Fatal(exam, err)
	}
	for _, s := range r.Steps {
		if s.TraceID == "" || s.Input == "" || len(s.Output) == 0 {
			t.Fatal(s)
		}
	}
	before := calls.Load()
	tiny := 0.00000001
	id, err = e.Start(ctx, Request{CourseID: course.ID, MaxCost: &tiny})
	if err != nil {
		t.Fatal(err)
	}
	if r = waitRun(t, e, id, "budget_exhausted"); r.Calls != 0 || before != calls.Load() {
		t.Fatal("overspend")
	}
	one := 1
	id, err = e.Start(ctx, Request{CourseID: course.ID, MaxCalls: &one})
	if err != nil {
		t.Fatal(err)
	}
	if r = waitRun(t, e, id, "budget_exhausted"); r.Calls != 1 || len(r.Steps) != 1 {
		t.Fatal("planner should be final at the cap")
	}
	before = calls.Load()
	cap := 2
	id, err = e.Start(ctx, Request{CourseID: course.ID, MaxCalls: &cap})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, id, "waiting_approval")
	if err = e.Approve(ctx, id, plan); err != nil {
		t.Fatal(err)
	}
	if r = waitRun(t, e, id, "budget_exhausted"); r.Calls != 2 || len(r.Steps) != 2 || calls.Load() != before+2 {
		t.Fatal(r)
	}
	cap = 4
	before = calls.Load()
	id, err = e.Start(ctx, Request{CourseID: course.ID, MaxCalls: &cap})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, id, "waiting_approval")
	if err = e.Approve(ctx, id, plan); err != nil {
		t.Fatal(err)
	}
	if r = waitRun(t, e, id, "budget_exhausted"); r.ExamID == "" || r.Calls != cap || calls.Load() != before+4 {
		t.Fatal("verified paper should survive missing coach", r)
	}
	plan.Count = 9
	before = calls.Load()
	id, err = e.Start(ctx, Request{CourseID: course.ID, MaxCalls: &cap})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, id, "waiting_approval")
	if err = e.Approve(ctx, id, plan); err != nil {
		t.Fatal(err)
	}
	if r = waitRun(t, e, id, "budget_exhausted"); r.Calls != cap || calls.Load() != before+4 {
		t.Fatal("parallel overspend", r)
	}
}
