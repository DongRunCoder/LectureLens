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
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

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

	// Mock DeepSeek server performing 1 tool call (hybrid_search) then returning grounded + 1 fabricated citation.
	turn := 0
	mockDS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		turn++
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
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "deepseek-chat",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message": map[string]any{
					"role":    "assistant",
					"content": "期权定价依赖无套利 Delta 对冲 [Slide 4 · BSM.pdf]，另外伪造一条 [Slide 99 · Fake.pdf]。",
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
	if len(resp.CitationAudit.VerifiedCitations) != 1 || len(resp.CitationAudit.UnverifiedCitations) != 1 {
		t.Fatalf("expected citation audit to catch fabricated Slide 99, got %+v", resp.CitationAudit)
	}
	if !strings.Contains(resp.AnswerZh, "Slide 99") {
		t.Fatalf("expected unverified citation warning in answer")
	}

	detail, err := tr.GetRunDetail(ctx, resp.TraceRunID)
	if err != nil || len(detail.Spans) < 4 {
		t.Fatalf("expected >=4 trace spans (2 llm + 1 tool + 1 verify), got %d err=%v", len(detail.Spans), err)
	}
}
