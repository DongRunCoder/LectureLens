package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/memory"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestSocraticPromptRecallsRelevantScopedMemory(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "recall.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	calc, err := r.CreateCourse(ctx, "MATH", "Calculus", "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := r.CreateCourse(ctx, "OTHER", "Different course", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.UpsertGlossaryTerm(ctx, calc.ID, "chain rule", "链式法则", ""); err != nil {
		t.Fatal(err)
	}
	memories := memory.NewCognitiveStore(store)
	remember := func(courseID, category, content string) memory.MemoryItem {
		t.Helper()
		item, err := memories.Remember(ctx, courseID, category, content)
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	for n := 0; n < 8; n++ {
		for evidence := 0; evidence < 4; evidence++ {
			remember("", "weakness", fmt.Sprintf("SQL join pitfall %d", n))
		}
	}
	remember(calc.ID, "misconception", "容易混淆极限与连续性的定义")
	remember(calc.ID, "misconception", "乘积法则与商法则的练习")
	remember(other.ID, "misconception", "链式法则来自其他课程的专用捷径")
	direct := remember(calc.ID, "misconception", "链式法则里常漏内层导数")
	alias := remember(calc.ID, "weakness", "On the chain rule, remember the inner derivative.")
	global := remember("", "preference", "请用中英双语讲解，避免太多术语。")
	remember("", "preference", "贪心算法用会议室排期做例子")

	captured := make(chan []memory.MemoryItem, 1)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var request struct {
			Messages []llm.ChatMessage `json:"messages"`
		}
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for _, message := range request.Messages {
			if payload, ok := strings.CutPrefix(message.Content, "Course & Memory Context JSON:\n"); ok {
				var context struct {
					Memory []memory.MemoryItem `json:"cognitive_memory"`
				}
				if err := json.Unmarshal([]byte(payload), &context); err != nil {
					t.Error(err)
				}
				captured <- context.Memory
				break
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{
			map[string]any{"message": llm.ChatMessage{Role: "assistant", Content: "你准备先观察哪个函数？"}},
		}})
	}))
	defer model.Close()
	engine := rag.NewEngine(store, r, nil)
	tutor := NewSocraticTutor(store, r, engine, memories, llm.NewDeepSeekClient(model.URL, nil), nil, nil, nil)
	session, err := tutor.CreateSession(ctx, calc.ID, "", "链式法则", "socratic")
	if err != nil {
		t.Fatal(err)
	}
	turn, err := tutor.SendTurn(ctx, TutorTurnRequest{SessionID: session.ID, Message: "关于链式法则，我该从哪里开始？", DeepSeekKey: "fixture"})
	if err != nil || !turn.GeneratedAI {
		t.Fatalf("fiducial tutor turn did not reach the model: %+v, %v", turn, err)
	}
	select {
	case items := <-captured:
		ids := make([]string, len(items))
		for i, item := range items {
			ids[i] = item.ID
		}
		if len(ids) != 3 || !slices.Contains(ids[:2], direct.ID) || !slices.Contains(ids[:2], alias.ID) || ids[2] != global.ID {
			t.Fatalf("expected two relevant local memories and one broad preference, got %+v", items)
		}
	default:
		t.Fatal("model request contained no cognitive memory payload")
	}
}
