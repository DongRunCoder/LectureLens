package memory

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
)

func TestRecallForTurnPrioritizesLatestTopicAndBudgetsGlobalMemory(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "context.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	seedMemoryCourses(t, store, "this-course", "other-course", "different-course")
	m := NewCognitiveStore(store)
	remember := func(course, category, content string) MemoryItem {
		t.Helper()
		item, err := m.Remember(ctx, course, category, content)
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	current := remember("this-course", "weakness", "Kosaraju component ordering")
	session := remember("this-course", "misconception", "Dijkstra negative weights")
	remember("other-course", "weakness", "Kosaraju implementation mistake from another course")
	remember("this-course", "weakness", "The interview topic is irrelevant")
	remember("", "misconception", "Kosaraju transpose")
	remember("", "weakness", "Kosaraju traversal")
	remember("", "weakness", "Kosaraju recursion")
	remember("", "preference", "[Complexity] Use diagrams to explain the recursion")
	remember("", "preference", "先用图解讲 Dijkstra")
	preference := remember("", "preference", "Please use diagrams to aid explanations.")
	localPreference := remember("this-course", "preference", "先给几何直觉再给证明")

	got, err := m.RecallForTurn(ctx, "this-course", "Dijkstra", "请问 Kosaraju", nil, 4)
	if err != nil || len(got) != 4 || got[0].ID != current.ID || got[2].ID != localPreference.ID || got[3].ID != preference.ID {
		t.Fatalf("unexpected recall order %+v, %v", got, err)
	}
	if got[1].CourseID != "" {
		t.Fatalf("expected one matching global note and one broad global preference: %+v", got)
	}
	narrow, err := m.RecallForTurn(ctx, "this-course", "Dijkstra", "请问 Kosaraju", nil, 1)
	if err != nil || len(narrow) != 1 || narrow[0].ID != current.ID {
		t.Fatalf("unexpected one-item recall %+v, %v", narrow, err)
	}
	resume, err := m.RecallForTurn(ctx, "this-course", "Dijkstra", "请解释一下", nil, 1)
	if err != nil || len(resume) != 1 || resume[0].ID != session.ID {
		t.Fatalf("a nontopical follow-up should recall the session topic: %+v, %v", resume, err)
	}
	noMatch, err := m.RecallForTurn(ctx, "this-course", "Topological sort", "请解释一下", nil, 6)
	if err != nil || len(noMatch) != 2 || noMatch[0].ID != localPreference.ID || noMatch[1].ID != preference.ID {
		t.Fatalf("expected only broad teaching preferences for an unrelated topic: %+v, %v", noMatch, err)
	}
	globalTopical := remember("", "misconception", "Laplace transform")
	topicalFirst, err := m.RecallForTurn(ctx, "different-course", "Laplace", "Please explain", nil, 2)
	if err != nil || len(topicalFirst) != 1 || topicalFirst[0].ID != globalTopical.ID {
		t.Fatalf("a broad global preference displaced the best topical match: %+v, %v", topicalFirst, err)
	}
}
