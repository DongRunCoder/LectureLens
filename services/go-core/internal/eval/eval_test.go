package eval

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

type fixtureOfflineSandbox struct{}

func (fixtureOfflineSandbox) ExecutePython(_ context.Context, code string) (agent.SandboxResult, error) {
	if strings.Contains(code, "import math") {
		return agent.SandboxResult{Passed: true, Stdout: "PASS"}, nil
	}
	return agent.SandboxResult{ErrorCode: "forbidden_import"}, nil
}

func TestOfflineEvalSuiteAndCrossVersionComparison(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "eval.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	skReg, _ := skills.NewRegistry(dir)
	tr := trace.NewTracer(store)
	h := NewHarness(store, nil, skReg, fixtureOfflineSandbox{}, tr)

	runA, err := h.RunSuite(context.Background(), "offline", "baseline-cs", "cs-algorithms-systems", nil)
	if err != nil {
		t.Fatalf("RunSuite A failed: %v", err)
	}
	if len(runA.Cases) != 8 || runA.ScoredCases != 8 || runA.OverallScore == nil || *runA.OverallScore < 99.0 {
		t.Fatalf("expected all 8 offline eval cases passing: %+v", runA)
	}

	runB, err := h.RunSuite(context.Background(), "offline", "quant-skill-v1", "quant-finance-econometrics", nil)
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

func TestEvalRejectsUnknownSkillAndPersistsSkippedWorkerCheck(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "evaluations.db")
	store, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHarness(store, nil, nil, nil, nil)
	if _, err := h.RunSuite(ctx, "offline", "wrong skill", "missing-skill", nil); !errors.Is(err, ErrEvalSkillNotFound) {
		t.Fatalf("unknown Skill did not fail: %v", err)
	}
	if runs, err := h.ListRuns(ctx, 10); err != nil || len(runs) != 0 {
		t.Fatalf("unknown Skill wrote an evaluation: %+v, %v", runs, err)
	}
	result, err := h.RunSuite(ctx, "offline", "no worker", "", nil)
	if err != nil || result.ScoredCases != 7 || result.OverallScore != nil || !result.Cases[5].Skipped {
		t.Fatalf("missing Worker was scored: %+v, %v", result, err)
	}
	if _, ok := result.Metrics["codeact_verifier"]; ok {
		t.Fatal("missing Worker has a metric score")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	h = NewHarness(store, nil, nil, fixtureOfflineSandbox{}, nil)
	saved, err := h.GetRun(ctx, result.ID)
	if err != nil || saved.OverallScore != nil || saved.ScoredCases != 7 || saved.Provenance.SkillRevision != result.Provenance.SkillRevision {
		t.Fatalf("incomplete score or provenance changed after restart: %+v, %v", saved, err)
	}
	full, err := h.RunSuite(ctx, "offline", "with worker", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.CompareRuns(ctx, result.ID, full.ID); !errors.Is(err, ErrIncompatibleRuns) {
		t.Fatalf("compared incomplete and complete scores: %v", err)
	}
}

func TestEvalLegacyHistoryMasksSyntheticWorkerScore(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-evaluations.db")
	store, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.DB().ExecContext(ctx, `
		INSERT INTO eval_runs
		(id, suite_name, mode, label, skill_id, model, overall_score, metrics_json, cases_json, created_at)
		VALUES ('old', 'offline_core_v2', 'offline', 'old fixture', 'general-academic', 'deterministic-ci', 100,
		'{"codeact_verifier":100}',
		'[{"id":"off-codeact-sandbox","metric":"codeact_verifier","name":"Legacy sandbox check","passed":true,"score":1,"detail":"Python Worker 未挂载"}]',
		'2025-01-02T03:04:05Z')`)
	if err != nil {
		_ = store.Close()
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	run, err := NewHarness(store, nil, nil, nil, nil).GetRun(ctx, "old")
	if err != nil || run.Label != "old fixture" || run.OverallScore != nil || len(run.Cases) != 1 ||
		!run.Cases[0].Skipped || run.Provenance.SkillRevision != "" {
		t.Fatalf("legacy record should survive with unknown provenance and a skipped check: %+v, %v", run, err)
	}
}
