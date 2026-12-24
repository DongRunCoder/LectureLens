package memory

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
)

func TestFSRSForgettingCurveAndScheduling(t *testing.T) {
	// Retrievability must decay monotonically as elapsed days increase.
	r0 := ComputeRetrievability(0, 2.0)
	r3 := ComputeRetrievability(3, 2.0)
	r14 := ComputeRetrievability(14, 2.0)
	if !(r0 > r3 && r3 > r14) {
		t.Fatalf("expected monotonic decay r0>r3>r14, got %.3f %.3f %.3f", r0, r3, r14)
	}

	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	prev := now.Add(-48 * time.Hour).Format(time.RFC3339)

	// Mastered outcome grows stability and reduces difficulty.
	stGood := UpdateFSRS(2.0, 5.0, 0, "mastered", prev, now)
	if stGood.Stability <= 2.0 || stGood.Difficulty >= 5.0 {
		t.Fatalf("expected stability up & difficulty down on mastered, got %+v", stGood)
	}

	// Wrong outcome increments lapses and sharply reduces stability.
	stWrong := UpdateFSRS(stGood.Stability, stGood.Difficulty, 0, "wrong", prev, now)
	if stWrong.Lapses != 1 || stWrong.Stability >= stGood.Stability*0.5 {
		t.Fatalf("expected lapse and stability drop on wrong, got %+v", stWrong)
	}

	// Long elapsed time triggers DueForReview.
	oldPractice := now.Add(-30 * 24 * time.Hour).Format(time.RFC3339)
	eval := EvaluateCurrentFSRS(2.0, 5.0, 0, oldPractice, "", now)
	if !eval.DueForReview || eval.Retrievability >= 0.78 {
		t.Fatalf("expected topic due for review after 30 days, got %+v", eval)
	}

	dueAt := now.Format(time.RFC3339)
	if EvaluateCurrentFSRS(2.0, 5.0, 0, prev, dueAt, now.Add(-time.Millisecond)).DueForReview {
		t.Fatal("topic became due before its scheduled review time")
	}
	if !EvaluateCurrentFSRS(2.0, 5.0, 0, prev, dueAt, now).DueForReview {
		t.Fatal("topic must be due at the scheduled review time")
	}
}

func TestCognitiveStoreDeduplicationAndCrossCourseRecall(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "mem.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	cs := NewCognitiveStore(store)
	ctx := context.Background()
	seedMemoryCourses(t, store, "course-A", "course-B")

	m1, err := cs.Remember(ctx, "", "preference", "先给几何直觉再给严谨公式证明")
	if err != nil {
		t.Fatalf("Remember global failed: %v", err)
	}
	m2, err := cs.Remember(ctx, "", "preference", "先给几何直觉再给严谨公式证明")
	if err != nil {
		t.Fatalf("Remember dedup failed: %v", err)
	}
	if m1.ID != m2.ID || m2.EvidenceCount != 2 || m2.Confidence <= m1.Confidence {
		t.Fatalf("expected deduplication with incremented evidence & confidence, got %+v vs %+v", m1, m2)
	}

	_, _ = cs.Remember(ctx, "course-A", "misconception", "矩阵求逆常忘检查行列式是否为零")
	_, _ = cs.Remember(ctx, "course-B", "weakness", "OLS 异方差标准误推导")

	recalled, err := cs.Recall(ctx, "course-A", 10)
	if err != nil || len(recalled) != 2 {
		t.Fatalf("expected 2 memories (global + course-A), got %d err=%v", len(recalled), err)
	}
}

func seedMemoryCourses(t *testing.T, store *db.Store, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if _, err := store.DB().Exec(
			"INSERT INTO courses (id, code, title, created_at, updated_at) VALUES (?, ?, ?, '', '')", id, id, id,
		); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLocalDayRepeats(t *testing.T) {
	tz := time.FixedZone("UTC+8", 8*3600)
	now := time.Date(2026, 12, 1, 7, 59, 0, 0, tz)
	previous := ""
	st := FSRSState{Stability: 1.5, Difficulty: 5}
	for i := 0; i < 10; i++ {
		st = UpdateFSRS(st.Stability, st.Difficulty, 0, "mastered", previous, now)
		previous = now.UTC().Format(time.RFC3339)
		next, err := time.Parse(time.RFC3339, st.NextReviewAt)
		if err != nil || next.Sub(now) > 72*time.Hour || st.Stability > 1.89 {
			t.Fatalf("%d %+v %v", i, st, err)
		}
		now = now.Add(time.Minute)
	}
	next := UpdateFSRS(st.Stability, st.Difficulty, 0, "mastered", now.Add(-time.Minute).UTC().Format(time.RFC3339), now)
	midnight := time.Date(2026, 12, 2, 0, 0, 0, 0, tz)
	across := UpdateFSRS(st.Stability, st.Difficulty, 0, "mastered", midnight.Add(-time.Minute).UTC().Format(time.RFC3339), midnight)
	if across.Stability <= next.Stability {
		t.Fatalf("missed day boundary %+v %+v", across, next)
	}
	wrong := UpdateFSRS(1.5, 5, 0, "wrong", previous, now)
	if wrong.Lapses != 1 || wrong.Stability >= 1.5 {
		t.Fatal(wrong)
	}
	mature := UpdateFSRS(14, 5, 0, "mastered", previous, now)
	if mature.Stability != 14 {
		t.Fatal(mature)
	}
}
