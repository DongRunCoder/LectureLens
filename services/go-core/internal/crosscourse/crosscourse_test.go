package crosscourse

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

func TestCrossCourseAlignmentROIRankingAndSoftTransfer(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "cc.db")
	store, err := db.Open(dbPath)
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
	for _, sample := range []struct{ courseID, topic string }{
		{cMath.ID, "Spectral Decomposition"}, {cCS.ID, "Hessian Matrix"},
	} {
		for range 2 {
			if _, err := r.RecordTutorTopicOutcome(ctx, sample.courseID, sample.topic, "mastered", ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	mock, err := r.CreateMockExam(ctx, repo.MockExam{CourseID: cMath.ID, QuestionsJSON: `[{"id":"q1"}]`, RubricJSON: `{}`})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.RecordPracticeAttemptAndEvolve(ctx, repo.PracticeAttempt{
		CourseID: cMath.ID, MockExamID: mock.ID, QuestionID: "q1", TopicTags: []string{"Rational inequalities"},
		UserAnswer: "x > 2", Outcome: "wrong", ErrorPattern: "Missed denominator restrictions",
	}); err != nil {
		t.Fatal(err)
	}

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

	readPracticeState := func() string {
		t.Helper()
		var state string
		if err := store.DB().QueryRow(`SELECT json_array(
			(SELECT json_group_array(json_array(id, course_id, topic, mastery_score, status, manual_override, attempts,
			 correct_count, partial_count, wrong_count, consecutive_correct, error_patterns_json, fsrs_stability, fsrs_difficulty,
			 fsrs_lapses, next_review_at, retrievability, last_practiced_at, updated_at)) FROM (SELECT * FROM topic_mastery ORDER BY id)),
			(SELECT json_group_array(json_array(id, course_id, mock_exam_id, question_id, topic_tags_json, user_answer,
			 grading_mode, outcome, score, error_pattern, ai_feedback, created_at)) FROM (SELECT * FROM practice_attempts ORDER BY id)))`).Scan(&state); err != nil {
			t.Fatal(err)
		}
		return state
	}
	before := readPracticeState()
	// Reopen the physical fixture as a v7 workspace. Historical practice data
	// has no marker that can distinguish old transfer writes from real evidence.
	if _, err := store.DB().Exec(`
		DROP TABLE mock_exam_variants;
		ALTER TABLE practice_attempts DROP COLUMN codeact_status;
		DROP TABLE tutor_session_completions;
		DROP TRIGGER rsi_retire_course_aliases;
		DROP TABLE rsi_skill_heads;
		DROP TABLE rsi_cycle_baselines;
		DROP TABLE cross_course_transfer_hints;
		DELETE FROM schema_migrations WHERE version > 7`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if after := readPracticeState(); after != before {
		t.Fatalf("v8 migration must leave existing evidence unchanged. before=%s after=%s", before, after)
	}
	r = repo.New(store)
	an = NewAnalyzer(store, r, rag.NewEngine(store, r, nil), nil, trace.NewTracer(store))
	if _, err := an.SaveTransferHints(ctx, foundEigen.ID, ""); !errors.Is(err, repo.ErrInvalidInput) {
		t.Fatalf("empty source should fail: %v", err)
	}
	if _, err := an.SaveTransferHints(ctx, foundEigen.ID, "other-course"); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("wrong cluster source should fail: %v", err)
	}
	if _, err := an.SaveTransferHints(ctx, foundEigen.ID, cFin.ID); !errors.Is(err, ErrTransferSourceNotReady) {
		t.Fatalf("unproven source should fail: %v", err)
	}
	res, err := an.SaveTransferHints(ctx, foundEigen.ID, cMath.ID)
	if err != nil || len(res.TransferHints) != 2 || res.CreatedCount != 2 {
		t.Fatalf("expected two transfer hints: %+v, %v", res, err)
	}
	duplicate, err := an.SaveTransferHints(ctx, foundEigen.ID, cMath.ID)
	if err != nil || duplicate.CreatedCount != 0 || !reflect.DeepEqual(duplicate.TransferHints, res.TransferHints) {
		t.Fatalf("repeating a transfer should return the existing hints: %+v, %v", duplicate, err)
	}
	if after := readPracticeState(); after != before {
		t.Fatalf("transferring should leave both existing and untracked members' practice state unchanged. before=%s after=%s", before, after)
	}

	live, err := an.GetCluster(ctx, foundEigen.ID)
	if err != nil || len(live.TransferHints) != 2 {
		t.Fatalf("persisted hints should be visible among cluster members: %+v, %v", live, err)
	}
	rescanned, err := an.Analyze(ctx, AnalyzeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var rescannedID string
	for _, cl := range rescanned.Clusters {
		if cl.ID == foundEigen.ID {
			t.Fatal("expected a new cluster ID on rescan")
		}
		if cl.CanonicalName == foundEigen.CanonicalName && len(cl.TransferHints) == 2 {
			rescannedID = cl.ID
		}
	}
	if rescannedID == "" {
		t.Fatalf("the same persisted hints should survive a rescan: %+v", rescanned)
	}
	if _, err := store.DB().Exec(`UPDATE topic_mastery SET next_review_at = '2000-01-01T00:00:00Z' WHERE course_id = ?`, cMath.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := an.SaveTransferHints(ctx, rescannedID, cMath.ID); !errors.Is(err, ErrTransferSourceNotReady) {
		t.Fatalf("due source should fail: %v", err)
	}
	if err := r.DeleteCourse(ctx, cFin.ID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM cross_course_transfer_hints`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("deleting a course should remove its hints only: %d, %v", count, err)
	}
}
