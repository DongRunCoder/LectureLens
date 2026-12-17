package trace

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
)

func TestTracerLifecycleAndRedaction(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	tr := NewTracer(store)
	ctx := context.Background()
	run := tr.StartRun(ctx, "agentic_rag", "course-1", "cs-algorithms-systems", "Explain Dijkstra with sk-supersecretkey12345")

	sp1 := run.StartSpan("retrieval", "hybrid_search", "", map[string]any{"query": "Dijkstra"})
	sp1.End(ctx, "ok", map[string]any{"hits": 3}, 0)

	sp2 := run.StartSpan("sandbox", "run_python_verify", sp1.ID(), map[string]any{"token": "Bearer abcdefghijklmnop"})
	sp2.End(ctx, "ok", map[string]any{"passed": true}, 120)
	run.AddUsage(450, 200, 0.0012)

	finished := run.Finish(ctx, "ok", "Verified Dijkstra shortest path proof.")
	if finished.TotalSteps != 2 || finished.TotalTokens != 450 {
		t.Fatalf("unexpected finished run stats: %+v", finished)
	}

	detail, err := tr.GetRunDetail(ctx, run.ID())
	if err != nil {
		t.Fatalf("GetRunDetail: %v", err)
	}
	if len(detail.Spans) != 2 {
		t.Fatalf("expected 2 spans, got %d", len(detail.Spans))
	}
	if strings.Contains(detail.Run.InputSummary, "sk-supersecret") {
		t.Fatalf("secret leaked in input_summary: %s", detail.Run.InputSummary)
	}
	if strings.Contains(detail.Spans[1].InputJSON, "abcdefghijklmnop") {
		t.Fatalf("bearer token leaked in span input: %s", detail.Spans[1].InputJSON)
	}
	if detail.Spans[1].ParentSpanID != detail.Spans[0].ID {
		t.Fatalf("expected parent span linkage")
	}

	runs, err := tr.ListRuns(ctx, "course-1", "agentic_rag", 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("ListRuns expected 1, got %d err=%v", len(runs), err)
	}
}
