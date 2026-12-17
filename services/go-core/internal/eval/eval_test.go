package eval

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

func TestOfflineEvalSuiteAndCrossVersionComparison(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "eval.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	skReg, _ := skills.NewRegistry(dir)
	tr := trace.NewTracer(store)
	h := NewHarness(store, nil, skReg, nil, tr)

	runA, err := h.RunSuite(context.Background(), "offline", "baseline-cs", "cs-algorithms-systems", "")
	if err != nil {
		t.Fatalf("RunSuite A failed: %v", err)
	}
	if len(runA.Cases) != 8 || runA.OverallScore < 99.0 {
		t.Fatalf("expected all 8 offline eval cases passing (~100%%), got overall=%.1f cases=%+v", runA.OverallScore, runA.Cases)
	}

	runB, err := h.RunSuite(context.Background(), "offline", "quant-skill-v1", "quant-finance-econometrics", "")
	if err != nil {
		t.Fatalf("RunSuite B failed: %v", err)
	}

	cmp, err := h.CompareRuns(context.Background(), runA.ID, runB.ID)
	if err != nil {
		t.Fatalf("CompareRuns failed: %v", err)
	}
	if cmp.RunA.Label != "baseline-cs" || cmp.RunB.Label != "quant-skill-v1" {
		t.Fatalf("unexpected comparison payload: %+v", cmp)
	}

	hist, err := h.ListRuns(context.Background(), 10)
	if err != nil || len(hist) != 2 {
		t.Fatalf("expected 2 persisted eval runs, got %d err=%v", len(hist), err)
	}
}
