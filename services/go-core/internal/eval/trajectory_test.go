package eval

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
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

func TestGoldenEvidenceFromRealHybridSearch(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	c, _ := r.CreateCourse(ctx, "MA101", "Matrices", "")
	_, _, err = r.CreateDocumentWithPages(ctx, repo.Document{CourseID: c.ID, DocType: "slides", Title: "Matrices", SHA256: "abc", FilePath: "notes"}, []repo.DocumentPage{{PageNo: 1, RawText: "A singular matrix has determinant zero."}})
	if err != nil {
		t.Fatal(err)
	}
	var forged atomic.Bool
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []llm.ChatMessage }
		json.NewDecoder(r.Body).Decode(&req)
		sys := req.Messages[0].Content
		m := llm.ChatMessage{Role: "assistant"}
		switch {
		case strings.Contains(sys, "Judge"):
			m.Content = `{"passed":true}`
		case strings.Contains(sys, "Verify each cited claim"):
			m.Content = `{"checks":[{"id":1,"supported":true,"quotes":{"[Slide 1]":"A singular matrix has determinant zero."}}]}`
			if forged.Load() {
				m.Content = strings.ReplaceAll(m.Content, "determinant zero", "positive determinant")
			}
		case len(req.Messages) == 2:
			m.ToolCalls = []llm.ToolCall{{Type: "function", ID: "search", Function: llm.ToolCallFunction{Name: "hybrid_search", Arguments: `{"query":"singular matrix"}`}}}
		default:
			if !strings.Contains(req.Messages[3].Content, "determinant zero") {
				t.Error("missing course evidence")
			}
			m.Content = "A singular matrix has determinant zero [Slide 1]."
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": m}}})
	}))
	defer model.Close()
	reg, _ := skills.NewRegistry(t.TempDir())
	h := NewHarness(store, llm.NewDeepSeekClient(model.URL, r), reg, nil, trace.NewTracer(store))
	v := secrets.NewVault()
	v.Set(secrets.ProviderDeepSeek, "sk-test-fixture01")
	_, err = h.AddGolden(ctx, GoldenInput{CourseID: c.ID, Input: json.RawMessage(`"Singular matrix?"`), Expected: "The determinant vanishes", Tools: []string{"hybrid_search"}, Citations: []string{"[Slide 1]"}}, v)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []bool{false, true} {
		forged.Store(bad)
		run, err := h.RunGolden(ctx, c.SkillID, "citation", v)
		if err != nil || run.Cases[0].Passed == bad || run.Cases[0].Trajectory.Citations == bad {
			t.Fatal(run, err)
		}
	}
}
