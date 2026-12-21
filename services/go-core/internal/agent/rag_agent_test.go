package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

func TestAuditCitationsRequiresExactLabels(t *testing.T) {
	slide := "[Slide 10 · Week 1.pdf]"
	recording := "[录音 123:09 · Lecture A]"
	evidence := map[string]rag.HybridHit{slide: {}, recording: {}}
	for _, tc := range []struct {
		name, answer         string
		verified, unverified []string
		score                float64
	}{
		{"no citations", "There is course evidence.", []string{}, []string{}, 0},
		{"abbreviated page and time", "[Slide 1] [Slide 10] [录音 123:09]", []string{}, []string{"[Slide 1]", "[Slide 10]", "[录音 123:09]"}, 0},
		{"exact and altered", slide + " " + slide + " " + recording + " [slide 10 · Week 1.pdf]", []string{slide, recording}, []string{"[slide 10 · Week 1.pdf]"}, 2.0 / 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := AuditCitations(tc.answer, evidence)
			if got.FaithfulnessScore != tc.score || !reflect.DeepEqual(got.VerifiedCitations, tc.verified) ||
				!reflect.DeepEqual(got.UnverifiedCitations, tc.unverified) {
				t.Fatalf("unexpected audit: %+v", got)
			}
		})
	}
}

func TestRAGAgentReActLoopAndCitationAudit(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "agent.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	r := repo.New(store)
	ctx := context.Background()
	course, _ := r.CreateCourseWithSkill(ctx, "FIN401", "Derivatives", "Fall 2026", "quant-finance-econometrics")
	_, _, _ = r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, DocType: "slides", Title: "BSM.pdf", FilePath: "bsm.pdf", SHA256: "sha-bsm",
	}, []repo.DocumentPage{
		{PageNo: 4, RawText: "Black-Scholes-Merton call option pricing relies on no-arbitrage Delta hedging.", Keywords: []string{"Black-Scholes", "Delta Hedging"}},
	})

	ragEng := rag.NewEngine(store, r, nil)
	_ = ragEng.UpsertConceptEdge(ctx, course.ID, "No-Arbitrage", "Black-Scholes", "prerequisite", "Risk-neutral replication", 0.9)
	skReg, _ := skills.NewRegistry(dir)
	tr := trace.NewTracer(store)

	// The draft and its independent evidence verdict come from separate calls.
	var turns atomic.Int32
	mockDS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		turn := turns.Add(1)
		if turn == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "deepseek-chat",
				"choices": []map[string]any{{
					"finish_reason": "tool_calls",
					"message": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"id":   "call_1",
							"type": "function",
							"function": map[string]any{
								"name":      "hybrid_search",
								"arguments": `{"query":"期权定价","limit":4}`,
							},
						}},
					},
				}},
				"usage": map[string]any{"prompt_tokens": 180, "prompt_cache_hit_tokens": 60, "completion_tokens": 25},
			})
			return
		}
		if turn == 3 {
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{
				"message": map[string]string{"content": `{"checks":[{"id":1,"supported":true,"quotes":{"[Slide 4 · BSM.pdf]":"Black-Scholes-Merton call option pricing relies on no-arbitrage Delta hedging."}}]}`},
			}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "deepseek-chat",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message": map[string]any{
					"role":    "assistant",
					"content": "期权定价依赖无套利 Delta 对冲 [Slide 4 · BSM.pdf]。",
				},
			}},
			"usage": map[string]any{"prompt_tokens": 300, "prompt_cache_hit_tokens": 180, "completion_tokens": 50},
		})
	}))
	defer mockDS.Close()

	dsClient := llm.NewDeepSeekClient(mockDS.URL, r)
	ag := NewRAGAgent(r, ragEng, dsClient, skReg, tr, nil)

	resp, err := ag.Ask(ctx, AskRequest{
		CourseID:    course.ID,
		Question:    "Black-Scholes 期权定价的核心假设是什么？",
		DeepSeekKey: "sk-mock",
	})
	if err != nil {
		t.Fatalf("Ask failed: %v", err)
	}
	if !resp.GeneratedAI || len(resp.ToolSteps) != 1 || resp.ToolSteps[0] != "hybrid_search" {
		t.Fatalf("expected 1 hybrid_search tool step, got %+v", resp)
	}
	if len(resp.CitationAudit.VerifiedCitations) != 1 || len(resp.CitationAudit.UnverifiedCitations) != 0 {
		t.Fatalf("expected verified label in supported reply, got %+v", resp.CitationAudit)
	}
	if !strings.Contains(resp.AnswerZh, "依赖无套利 Delta 对冲") || turns.Load() != 3 {
		t.Fatalf("expected the supported draft after evidence verification, got %+v", resp)
	}

	detail, err := tr.GetRunDetail(ctx, resp.TraceRunID)
	if err != nil || len(detail.Spans) < 4 {
		t.Fatalf("expected >=4 trace spans (2 llm + 1 tool + 1 verify), got %d err=%v", len(detail.Spans), err)
	}
}

func TestRAGAgentWithholdsContradictoryDraftWithAValidCitation(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "agent.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "PHY", "Mechanics", "")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, DocType: "slides", Title: "Mechanics.pdf", FilePath: "mechanics.pdf", SHA256: "mechanics",
	}, []repo.DocumentPage{{PageNo: 1, RawText: "The kinetic coefficient in this exercise is 0.4."}})
	if err != nil {
		t.Fatal(err)
	}
	eng := rag.NewEngine(store, r, nil)
	for _, tc := range []struct{ name, draft, finish string }{
		{"contradictory numeric draft", "这个练习的动摩擦系数是 0.9。", "stop"},
		{"truncated draft after valid citation", "这个练习的动摩擦系数是 0.4。", "length"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var turns atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				turn := turns.Add(1)
				finish := tc.finish
				msg := llm.ChatMessage{Role: "assistant", Content: tc.draft + "[Slide 1 · Mechanics.pdf]"}
				if turn == 1 {
					finish = "tool_calls"
					msg = llm.ChatMessage{Role: "assistant", ToolCalls: []llm.ToolCall{{
						ID: "find-source", Type: "function",
						Function: llm.ToolCallFunction{Name: "hybrid_search", Arguments: `{"query":"kinetic coefficient"}`},
					}}}
				}
				if turn > 2 {
					t.Error("the draft should be rejected before a verifier call")
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": msg, "finish_reason": finish}}})
			}))
			defer upstream.Close()
			agent := NewRAGAgent(r, eng, llm.NewDeepSeekClient(upstream.URL, nil), nil, nil, nil)
			resp, err := agent.Ask(ctx, AskRequest{CourseID: course.ID, Question: "What is the kinetic coefficient?", DeepSeekKey: "fixture-key"})
			if err != nil || resp.GeneratedAI || strings.Contains(resp.AnswerZh, tc.draft) || !strings.Contains(resp.AnswerZh, "0.4") ||
				!strings.Contains(resp.AnswerZh, "模型回答未通过课程证据核对") || len(resp.Citations) != 1 {
				t.Fatalf("expected evidence-only fallback, got %+v, err=%v", resp, err)
			}
		})
	}
}
