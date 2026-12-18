package crosscourse

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

func TestCrossCourseAlignmentROIRankingAndSoftTransfer(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "cc.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	r := repo.New(store)
	ragEng := rag.NewEngine(store, r, nil)
	tr := trace.NewTracer(store)
	ctx := context.Background()

	cMath, _ := r.CreateCourseWithSkill(ctx, "MATH 240", "Linear Algebra", "Fall 2026", "math-proof-calculus")
	cCS, _ := r.CreateCourseWithSkill(ctx, "CS 320", "Algorithms & ML", "Fall 2026", "cs-algorithms-systems")
	cFin, _ := r.CreateCourseWithSkill(ctx, "FIN 401", "Quantitative Derivatives", "Fall 2026", "quant-finance-econometrics")

	// Seed 3-course overlapping Eigenvalue / Hessian / Covariance concept (with different local names!)
	_ = ragEng.UpsertConceptEdge(ctx, cMath.ID, "Spectral Decomposition", "Quadratic Forms", "prerequisite", "Symmetric eigenvalues", 0.9)
	_ = ragEng.UpsertConceptEdge(ctx, cCS.ID, "Hessian Matrix", "Newton Optimization", "prerequisite", "Positive definite curvature", 0.9)
	_ = ragEng.UpsertConceptEdge(ctx, cFin.ID, "Covariance Matrix PSD", "Portfolio Variance", "prerequisite", "Markowitz risk matrix", 0.9)

	// Seed 2-course DP / Binomial Tree cluster where CS is ALREADY mastered -> Transfer Shortcut!
	_ = ragEng.UpsertConceptEdge(ctx, cCS.ID, "Dynamic Programming", "Shortest Path DP", "prerequisite", "Bellman recurrence", 0.9)
	_ = ragEng.UpsertConceptEdge(ctx, cFin.ID, "Binomial Tree Backward Induction", "American Option Pricing", "prerequisite", "Multi-step backward pricing", 0.9)
	_, _ = r.UpdateTopicManualOverride(ctx, cCS.ID, "Dynamic Programming", "force_mastered")
	_, _ = r.UpdateTopicManualOverride(ctx, cFin.ID, "Binomial Tree Backward Induction", "force_weak")

	an := NewAnalyzer(store, r, ragEng, nil, tr)
	rep, err := an.Analyze(ctx, AnalyzeOptions{})
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}
	if len(rep.Clusters) < 2 {
		t.Fatalf("expected >=2 cross-course shared clusters, got %+v", rep.Clusters)
	}
	if len(rep.TransferShortcuts) < 1 {
		t.Fatalf("expected >=1 transfer shortcut (CS mastered -> FIN weak), got %+v", rep)
	}

	var foundEigen, foundDP *SharedCluster
	for i := range rep.Clusters {
		if strings.Contains(rep.Clusters[i].CanonicalName, "Eigenvalues") {
			foundEigen = &rep.Clusters[i]
		}
		if strings.Contains(rep.Clusters[i].CanonicalName, "Dynamic Programming") {
			foundDP = &rep.Clusters[i]
		}
	}
	if foundEigen == nil || foundEigen.CourseCount != 3 {
		t.Fatalf("expected 3-course Eigenvalues cluster across MATH+CS+FIN, got %+v", foundEigen)
	}
	if foundDP == nil || !foundDP.TransferReady {
		t.Fatalf("expected DP cluster marked TransferReady, got %+v", foundDP)
	}

	// Verify soft transfer sync: mastering FIN updates FIN fully and keeps sibling soft-capped <= 0.72 (never auto-mastered).
	res, err := an.ApplyCrossCourseOutcome(ctx, foundEigen.ID, cMath.ID, "mastered")
	if err != nil {
		t.Fatalf("ApplyCrossCourseOutcome failed: %v", err)
	}
	if len(res.SiblingSoftSync) != 2 {
		t.Fatalf("expected 2 sibling soft-synced courses, got %d", len(res.SiblingSoftSync))
	}
	for _, sib := range res.SiblingSoftSync {
		if sib.Status == "mastered" || sib.MasteryScore > 0.72 {
			t.Fatalf("soft transfer must not falsely mark sibling mastered, got %+v", sib)
		}
	}

	// ListClusters must immediately reflect the updated live mastery without requiring a full re-analyze.
	liveClusters, err := an.ListClusters(ctx, 10)
	if err != nil {
		t.Fatalf("ListClusters after soft_sync failed: %v", err)
	}
	refreshedPrimary := false
	for _, cl := range liveClusters {
		if cl.ID == foundEigen.ID {
			for _, m := range cl.Members {
				if m.CourseID == cMath.ID && m.MasteryScore >= 0.80 {
					refreshedPrimary = true
				}
			}
		}
	}
	if !refreshedPrimary {
		t.Fatalf("expected ListClusters to reflect live updated primary mastery immediately, got %+v", liveClusters)
	}
}
