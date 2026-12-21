package eval

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

type workflowSandbox struct {
	t     *testing.T
	calls int
}

func (sandbox *workflowSandbox) ExecutePython(_ context.Context, code string) (agent.SandboxResult, error) {
	sandbox.calls++
	if !strings.Contains(code, "from fractions import Fraction") || !strings.Contains(code, "Fraction(") {
		sandbox.t.Errorf("expected the grading expression checker")
	}
	return agent.SandboxResult{Passed: true, Stdout: "{\"matched\": true}\n"}, nil
}

func TestBusinessEvaluationExecutesAndIsolatesWorkflows(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "profile.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	profile := repo.New(store)
	existing, err := profile.CreateCourse(ctx, "EXIST", "Existing user course", "")
	if err != nil {
		t.Fatal(err)
	}
	sandbox := &workflowSandbox{t: t}
	eval := NewHarness(store, nil, nil, sandbox, nil)
	if _, err := eval.RunSuite(ctx, "live_judge", "", "", nil); !errors.Is(err, ErrJudgeUnconfigured) {
		t.Fatalf("expected unconfigured Judge error, got %v", err)
	}
	result, err := eval.RunSuite(ctx, "workflow", "business fixtures", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Cases) != 4 || result.OverallScore == nil || *result.OverallScore != 100 || result.TotalCost != 0 || sandbox.calls != 2 {
		t.Fatalf("unexpected business report: %+v, worker calls=%d", result, sandbox.calls)
	}
	if result.Cases[3].ID != "business-grading" || !strings.Contains(result.Cases[3].Detail, "CodeAct") {
		t.Fatalf("grading case did not report worker evidence: %+v", result.Cases[3])
	}
	saved, err := eval.GetRun(ctx, result.ID)
	if err != nil || saved.Mode != "workflow" || saved.SuiteName != "business_workflow_v3" || len(saved.Cases) != 4 {
		t.Fatalf("could not reopen evaluation results: %+v %v", saved, err)
	}
	courses, err := profile.ListCourses(ctx)
	if err != nil || len(courses) != 1 || courses[0].ID != existing.ID {
		t.Fatalf("business fixtures leaked to the profile: %+v %v", courses, err)
	}
	for _, table := range []string{"transcript_segments", "tutor_messages", "mock_exams", "practice_attempts", "topic_mastery", "api_usage_logs"} {
		var leaked int
		if err := store.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&leaked); err != nil || leaked != 0 {
			t.Errorf("%s leaked %d records, err=%v", table, leaked, err)
		}
	}
}

func TestLiveJudgeReceivesActualOutputsAndCannotRescueInvalidGrade(t *testing.T) {
	for _, broken := range []bool{false, true} {
		t.Run(map[bool]string{false: "complete", true: "bad-grader-output"}[broken], func(t *testing.T) {
			recent := map[string]int{}
			var lock sync.Mutex
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+fixtureKey {
					t.Error("missing isolated upstream fixture key")
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				var request struct {
					Messages []llm.ChatMessage `json:"messages"`
				}
				if json.NewDecoder(r.Body).Decode(&request) != nil || len(request.Messages) < 2 {
					t.Error("invalid eval request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				first, last := request.Messages[0].Content, request.Messages[len(request.Messages)-1].Content
				reply := llm.ChatMessage{Role: "assistant"}
				if strings.Contains(first, "Evaluate the observed software output") {
					var judge struct {
						CaseID   string          `json:"case_id"`
						Observed json.RawMessage `json:"observed_workflow"`
					}
					if json.Unmarshal([]byte(last), &judge) != nil ||
						!strings.Contains(string(judge.Observed), "live-fixture-marker") {
						t.Errorf("Judge did not receive the workflow's actual upstream-produced output: %s", last)
					}
					lock.Lock()
					recent[judge.CaseID]++
					lock.Unlock()
					reply.Content = `{"score":0.90,"reason":"实际结果与样本相符。"}`
				} else {
					var ok bool
					reply, ok = workflowFixtureReply(request.Messages)
					if !ok {
						t.Error("unexpected business model request")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					switch {
					case strings.Contains(first, "ASR transcript proofreader"):
						reply.Content = strings.Replace(reply.Content, "局部曲率。", "局部曲率。live-fixture-marker", 1)
					case strings.Contains(first, "university TA grading"):
						reply.Content = strings.Replace(reply.Content, "相等。", "相等。live-fixture-marker", 1)
						if broken {
							reply.Content = `{"ai_feedback_zh":"无有效分数。"}`
						}
					case strings.Contains(first, "Socratic STEM/CS/Quant Tutor"):
						reply.Content = strings.TrimSuffix(reply.Content, "？") + " live-fixture-marker？"
					case strings.Contains(first, "Agentic Course Tutor") && len(reply.ToolCalls) == 0:
						reply.Content = strings.Replace(reply.Content, workflowCitation, "live-fixture-marker "+workflowCitation, 1)
					}
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": "deepseek-chat", "choices": []map[string]any{{"message": reply}},
					"usage": map[string]int64{"prompt_tokens": 50, "completion_tokens": 10},
				})
			}))
			defer upstream.Close()
			store, err := db.Open(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			eval := NewHarness(store, llm.NewDeepSeekClient(upstream.URL, repo.New(store)), nil, &workflowSandbox{t: t}, nil)
			vault := secrets.NewVault()
			vault.Set(secrets.ProviderDeepSeek, fixtureKey)
			run, err := eval.RunSuite(context.Background(), "live_judge", "live business", "", vault)
			if err != nil {
				t.Fatal(err)
			}
			if run.SuiteName != "live_business_judge_v3" || len(run.Cases) != 4 || run.TotalCost <= 0 {
				t.Fatalf("invalid live report: %+v", run)
			}
			if run.Model != "deepseek/deepseek-chat" || run.Provenance.SkillRevision == "" || run.Provenance.SkillVersion == "" {
				t.Fatalf("live provider or Skill provenance missing: %+v", run)
			}
			saved, err := eval.GetRun(context.Background(), run.ID)
			if err != nil || len(saved.Provenance.Models) == 0 ||
				saved.Provenance.SkillRevision != run.Provenance.SkillRevision || saved.Model != run.Model {
				t.Fatalf("lost provenance on readback: %+v, %v", saved, err)
			}
			if !broken {
				found := false
				for _, m := range saved.Provenance.Models {
					if m.Feature == "exam_grade" && m.Requests == 2 {
						found = true
					}
				}
				if !found {
					t.Fatalf("expected both real grader calls in run provenance: %+v", saved.Provenance.Models)
				}
			}
			lock.Lock()
			defer lock.Unlock()
			for _, result := range run.Cases {
				wantJudge := 1
				if broken && result.ID == "business-grading" {
					wantJudge = 0
				}
				if recent[result.ID] != wantJudge || result.Passed != (wantJudge == 1) {
					t.Errorf("unexpected case result: %+v, judge calls=%d", result, recent[result.ID])
				}
			}
		})
	}
}

func TestLiveJudgeDoesNotSaveScoreWhenProviderRejectsBilling(t *testing.T) {
	theProvider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"Arrearage","message":"Access denied, please check account status."}}`))
	}))
	defer theProvider.Close()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	harness := NewHarness(store, llm.NewDeepSeekClient(theProvider.URL, repo.New(store)), nil, nil, nil)
	vault := secrets.NewVault()
	vault.Set(secrets.ProviderDeepSeek, fixtureKey)
	if _, err := harness.RunSuite(context.Background(), "live_judge", "billing rejected", "", vault); !errors.Is(err, ErrJudgeBalance) {
		t.Fatalf("run reported %v, want billing error", err)
	}
	runs, err := harness.ListRuns(context.Background(), 25)
	if err != nil || len(runs) != 0 {
		t.Fatalf("billing failure saved an eval score: runs=%v, err=%v", runs, err)
	}
}
