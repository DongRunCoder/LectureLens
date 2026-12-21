package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

func TestSocraticCourseClaimsRequireSupportingEvidence(t *testing.T) {
	const (
		label     = "[Slide 1 · Graphs]"
		source    = "Dijkstra requires nonnegative edge weights. No exceptions are stated."
		valid     = "Dijkstra 要求边权非负 " + label + "。"
		concise   = "Dijkstra 的边权必须非负 " + label + "。"
		incorrect = "Dijkstra 允许负边权 " + label + "。"
		question  = "你会先检查边权的哪一个条件？"
		verdict   = `{"checks":[{"id":1,"supported":true,"quotes":{"` + label + `":"` + source + `"}}]}`
	)
	ctx := context.Background()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "GRAPH", "Shortest paths", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, DocType: "slides", Title: "Graphs", FilePath: "graphs.pdf", SHA256: "tutor-evidence-fixture",
	}, []repo.DocumentPage{{PageNo: 1, RawText: source}, {PageNo: 2, RawText: "Dijkstra uses a priority queue."}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, draft, verdict, finish string
		retry                        string
		verifyCalls, replyRefs       int
		wantAI, tools, invalidRetry  bool
	}{
		{name: "supported", draft: valid, verdict: verdict, verifyCalls: 1, replyRefs: 1, wantAI: true},
		{name: "semantic contradiction", draft: incorrect, verdict: `{"checks":[{"id":1,"supported":false}]}`, verifyCalls: 1, replyRefs: 2},
		{name: "invented quote", draft: valid, verdict: strings.Replace(verdict, source, "A fabricated evidence quote.", 1), verifyCalls: 1, replyRefs: 2},
		{name: "uncited declaration", draft: "Dijkstra 允许负边权。", replyRefs: 2},
		{name: "uncited guidance", draft: question, wantAI: true},
		{name: "unknown citation", draft: "Dijkstra 允许负边权 [Slide 3 · Graphs]。", replyRefs: 2},
		{name: "truncated model reply", draft: valid, finish: "length", replyRefs: 2},
		{name: "retry succeeds after truncation", draft: strings.Repeat(incorrect, 35), finish: "length", retry: concise, verdict: verdict, verifyCalls: 1, replyRefs: 1, wantAI: true},
		{name: "malformed structured retry falls back", draft: incorrect, finish: "length", retry: valid, invalidRetry: true, replyRefs: 2},
		{name: "retry succeeds after empty stop", finish: "stop", retry: concise, verdict: verdict, verifyCalls: 1, replyRefs: 1, wantAI: true},
		{name: "filtered reply is not retried", draft: valid, finish: "content_filter", replyRefs: 2},
		{name: "tool reply is not retried", draft: valid, finish: "length", tools: true, replyRefs: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var verifications, drafts atomic.Int32
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				var payload struct {
					Messages       []llm.ChatMessage `json:"messages"`
					ResponseFormat struct {
						Type string `json:"type"`
					} `json:"response_format"`
				}
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil || len(payload.Messages) < 2 {
					t.Errorf("invalid model request: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				content, finish := tc.draft, tc.finish
				var toolCalls []llm.ToolCall
				if strings.Contains(payload.Messages[0].Content, "Verify each cited claim") {
					verifications.Add(1)
					if !strings.Contains(payload.Messages[1].Content, source) || !strings.Contains(payload.Messages[1].Content, label) {
						t.Error("semantic check did not receive the original selected course evidence")
					}
					content, finish = tc.verdict, "stop"
				} else if !strings.Contains(payload.Messages[0].Content, "Socratic STEM/CS/Quant Tutor") {
					t.Error("unexpected provider request")
					w.WriteHeader(http.StatusBadRequest)
					return
				} else {
					if !strings.Contains(payload.Messages[0].Content, "omit superseded values") {
						t.Error("tutor prompt omitted active-constraint reporting instructions")
					}
					if drafts.Add(1) > 1 {
						if !strings.Contains(payload.Messages[0].Content, "substantially shorter") {
							t.Error("retry did not ask the model to finish with a shorter answer")
						}
						for _, message := range payload.Messages {
							if tc.draft != "" && strings.Contains(message.Content, tc.draft) {
								t.Error("truncated draft was reused as model context")
							}
						}
						if tc.retry != "" {
							content, finish = tc.retry, "stop"
						}
						if tc.finish == "length" {
							if payload.ResponseFormat.Type != "json_object" {
								t.Error("length retry did not switch to structured short output")
							}
							if tc.retry != "" && !tc.invalidRetry {
								wrapped, _ := json.Marshal(map[string]string{"reply": content})
								content = string(wrapped)
							}
						}
					}
					if tc.tools {
						toolCalls = []llm.ToolCall{{ID: "fake-tool", Type: "function"}}
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"usage": map[string]any{"prompt_tokens": 91, "completion_tokens": 32,
						"completion_tokens_details": map[string]int{"reasoning_tokens": 6}},
					"choices": []any{map[string]any{"message": map[string]any{
						"role": "assistant", "content": content, "tool_calls": toolCalls, "reasoning_content": "private fixture deliberation",
					}, "finish_reason": finish}},
				})
			}))
			defer model.Close()
			client := llm.NewDeepSeekClient(model.URL, nil)
			tracer := trace.NewTracer(store)
			tutor := NewSocraticTutor(store, r, rag.NewEngine(store, r, nil), nil, client, nil, tracer, nil)
			sess, err := tutor.CreateSession(ctx, course.ID, "", "Dijkstra", "direct")
			if err != nil {
				t.Fatal(err)
			}
			turn, err := tutor.SendTurn(ctx, TutorTurnRequest{SessionID: sess.ID, Message: "What does Dijkstra assume about edge weights?", DeepSeekKey: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			reply := turn.ReplyMessage
			wantDraft, wantDrafts := tc.draft, int32(1)
			if (tc.finish == "length" || tc.draft == "") && !tc.tools {
				wantDrafts = 2
				if tc.retry != "" {
					wantDraft = tc.retry
				}
			}
			if drafts.Load() != wantDrafts {
				t.Fatalf("received %d draft calls, wanted %d", drafts.Load(), wantDrafts)
			}
			var recorded []tutorDraftAttempt
			traceDetail, err := tracer.GetRunDetail(ctx, reply.TraceRunID)
			if err != nil {
				t.Fatal(err)
			}
			for _, span := range traceDetail.Spans {
				if span.SpanType != "llm" {
					continue
				}
				var record struct {
					Attempts []tutorDraftAttempt `json:"attempts"`
				}
				if err := json.Unmarshal([]byte(span.OutputJSON), &record); err != nil ||
					strings.Contains(span.OutputJSON, "private fixture deliberation") || (tc.draft != "" && strings.Contains(span.OutputJSON, tc.draft)) {
					t.Fatalf("unsafe or malformed draft trace: %s (%v)", span.OutputJSON, err)
				}
				recorded = record.Attempts
			}
			if len(recorded) != int(wantDrafts) || recorded[0].FinishReason != tc.finish ||
				recorded[0].PromptTokens != 91 || recorded[0].CompletionTokens != 32 || recorded[0].ReasoningTokens != 6 {
				t.Fatalf("missing draft diagnostics: %+v", recorded)
			}
			if tc.finish == "length" && !tc.tools && recorded[1].MaxTokens <= recorded[0].MaxTokens {
				t.Fatalf("length retry received the same output limit: %+v", recorded)
			}
			if tc.finish == "length" && tc.wantAI && recorded[0].RepeatedWindows == 0 {
				t.Fatalf("repetitive truncated response was missing a repetition diagnostic: %+v", recorded)
			}
			if turn.GeneratedAI != tc.wantAI || len(reply.Citations) != tc.replyRefs || int(verifications.Load()) != tc.verifyCalls {
				t.Fatalf("unexpected annotated reply: %+v, AI=%t, calls=%d", reply, turn.GeneratedAI, verifications.Load())
			}
			if tc.wantAI && reply.Content != wantDraft || !tc.wantAI && (strings.Contains(reply.Content, tc.draft) || !strings.Contains(reply.Content, source)) {
				t.Fatalf("unexpected visible reply: %q", reply.Content)
			}
			detail, err := tutor.GetSessionDetail(ctx, sess.ID)
			if err != nil || len(detail.Messages) != 2 || detail.Messages[1].Content != reply.Content || len(detail.Messages[1].Citations) != tc.replyRefs {
				t.Fatalf("unexpected saved messages: %+v, %v", detail.Messages, err)
			}
		})
	}
}
