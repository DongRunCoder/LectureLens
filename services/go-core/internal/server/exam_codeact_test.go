package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

type examSandboxFunc func(context.Context, string) (agent.SandboxResult, error)

func (f examSandboxFunc) ExecutePython(ctx context.Context, code string) (agent.SandboxResult, error) {
	return f(ctx, code)
}

func TestMockExamGradingUsesCodeActEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, mode, answer, rubric string
		sandboxOutput, wantStatus  string
		missingAcknowledgment      bool
		recoverAcknowledgment      bool
		wantSandbox, wantProvider  bool
	}{
		{name: "strict pending", mode: "ai", answer: "1 or 2", rubric: "0.5"},
		{name: "matched", mode: "ai", answer: "1 / 2", rubric: "0.5", sandboxOutput: "true", wantStatus: "matched", wantSandbox: true, wantProvider: true},
		{name: "mismatched", mode: "ai", answer: "1 / 3", rubric: "0.5", sandboxOutput: "false", wantStatus: "mismatched", wantSandbox: true, wantProvider: true},
		{name: "worker offline", mode: "ai", answer: "1 / 2", rubric: "0.5", wantStatus: "unavailable", wantSandbox: true, wantProvider: true},
		{name: "missing rubric value", mode: "ai", answer: "1 / 2", rubric: "Explain your geometric reasoning.", wantStatus: "not_applicable", wantProvider: true},
		{name: "unsupported answer", mode: "ai", answer: "Using the mean", rubric: "0.5", wantStatus: "not_applicable", wantProvider: true},
		{name: "unacknowledged evidence", mode: "ai", answer: "1 / 2", rubric: "0.5", sandboxOutput: "true", wantStatus: "matched", missingAcknowledgment: true, wantSandbox: true, wantProvider: true},
		{name: "acknowledgment recovered", mode: "ai", answer: "1 / 2", rubric: "0.5", sandboxOutput: "true", wantStatus: "matched", missingAcknowledgment: true, recoverAcknowledgment: true, wantSandbox: true, wantProvider: true},
		{name: "self", mode: "self", answer: "1 / 2", rubric: "0.5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			store, err := db.Open(filepath.Join(dir, "codeact-grade.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			ctx := context.Background()
			repository := repo.New(store)
			course, err := repository.CreateCourse(ctx, "CALC", "Arithmetic", "")
			if err != nil {
				t.Fatal(err)
			}
			rubric, err := json.Marshal([]map[string]string{{"question_id": "q1", "answer_summary": tc.rubric}})
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "strict pending" {
				rubric = []byte(`[{"question_id":"q1","answer_summary":"0.5","exact_final_answer":true,"steps_bilingual":["halve the input"]}]`)
			}
			paper, err := repository.CreateMockExam(ctx, repo.MockExam{
				CourseID: course.ID, Title: "Practice paper",
				QuestionsJSON: `[{"id":"q1","question_type":"calculation","topic_tags":["Arithmetic"],"prompt_en":"What is half of one?"}]`,
				RubricJSON:    string(rubric),
			})
			if err != nil {
				t.Fatal(err)
			}

			sandboxCalls := 0
			sandbox := examSandboxFunc(func(_ context.Context, code string) (agent.SandboxResult, error) {
				sandboxCalls++
				if !strings.Contains(code, `Fraction("0.5")`) || !strings.Contains(code, `Fraction("1")`) {
					t.Errorf("the fixed comparison did not receive both saved and submitted values: %q", code)
				}
				if tc.sandboxOutput == "" {
					return agent.SandboxResult{}, errors.New("fixture worker unavailable")
				}
				return agent.SandboxResult{Passed: true, Stdout: `{"matched":` + tc.sandboxOutput + `}`}, nil
			})
			providerCalls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				providerCalls++
				var chat struct {
					Messages []llm.ChatMessage `json:"messages"`
				}
				if err := json.NewDecoder(req.Body).Decode(&chat); err != nil || len(chat.Messages) != 2 {
					t.Error("invalid grading payload")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var request struct {
					Comparison *struct {
						Status string `json:"status"`
					} `json:"codeact_verification"`
				}
				if err := json.Unmarshal([]byte(chat.Messages[1].Content), &request); err != nil {
					t.Error(err)
				}
				content := `{"score":70,"outcome":"partial","ai_feedback_zh":"本地评分标准。"}`
				if providerCalls == 2 && !strings.Contains(chat.Messages[0].Content, "codeact_status did not match") {
					t.Error("format retry did not describe the validation error")
				}
				if tc.sandboxOutput != "" {
					if request.Comparison == nil || request.Comparison.Status != tc.wantStatus {
						t.Errorf("local comparison missing from provider request: %s", chat.Messages[1].Content)
					}
					if !tc.missingAcknowledgment || tc.recoverAcknowledgment && providerCalls == 2 {
						content = strings.TrimSuffix(content, "}") + `,"codeact_status":"` + tc.wantStatus + `"}`
					}
				} else if request.Comparison != nil {
					t.Error("unavailable or inapplicable verification was sent as evidence")
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model":   "deepseek-chat",
					"choices": []map[string]any{{"message": map[string]any{"content": content}}},
				})
			}))
			defer upstream.Close()
			handler := New(Dependencies{
				Store: store, Repo: repository, DataDir: dir, Sandbox: sandbox,
				DeepSeek: llm.NewDeepSeekClient(upstream.URL, repository), Token: "test-secret-session-token-123456",
			}).Handler()
			syncTestSecrets(t, handler, `{"deepseek":"sk-fixture-codeact-grading"}`)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/mock-exams/"+paper.ID+"/submit",
				strings.NewReader(`{"question_id":"q1","grading_mode":"`+tc.mode+`","outcome":"partial","user_answer":"`+tc.answer+`"}`))
			req.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if (sandboxCalls > 0) != tc.wantSandbox || sandboxCalls > 1 {
				t.Errorf("expected sandbox=%t, got %d calls", tc.wantSandbox, sandboxCalls)
			}
			wantCalls := 0
			if tc.wantProvider {
				wantCalls = 1
			}
			if tc.missingAcknowledgment {
				wantCalls = 2
			}
			if providerCalls != wantCalls {
				t.Errorf("expected %d AI calls, got %d", wantCalls, providerCalls)
			}
			attempts, err := repository.ListPracticeAttempts(ctx, paper.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "strict pending" {
				if rec.Code != 422 || len(attempts) != 0 || !strings.Contains(rec.Body.String(), `"needs_review":true`) || !strings.Contains(rec.Body.String(), "halve the input") || strings.Contains(rec.Body.String(), `"score":`) {
					t.Fatalf("expected review only, got %d %s", rec.Code, rec.Body)
				}
				return
			}
			if tc.missingAcknowledgment && !tc.recoverAcknowledgment {
				if rec.Code != http.StatusBadGateway || len(attempts) != 0 {
					t.Fatalf("unacknowledged evidence must not produce a grade: %d %s, attempts=%v", rec.Code, rec.Body, attempts)
				}
				return
			}
			if rec.Code != http.StatusOK || len(attempts) != 1 {
				t.Fatalf("grading: %d %s, attempts=%v", rec.Code, rec.Body, attempts)
			}
			if tc.wantStatus != "" && !strings.Contains(rec.Body.String(), `"codeact_status":"`+tc.wantStatus+`"`) {
				t.Fatalf("expected verification status %q in %s", tc.wantStatus, rec.Body)
			}
			if attempts[0].CodeActStatus != tc.wantStatus {
				t.Fatalf("saved verification status %q, want %q", attempts[0].CodeActStatus, tc.wantStatus)
			}
			mastery, err := repository.ListTopicMastery(ctx, course.ID)
			if err != nil || len(mastery) != 1 || mastery[0].Attempts != 1 {
				t.Fatalf("grade should record exactly one FSRS event: %+v, err=%v", mastery, err)
			}
		})
	}
}
