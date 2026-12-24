package repo

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
)

func TestMasteryIdentitySharesUnambiguousGlossaryAndCase(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "mastery.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := New(store)
	course, err := r.CreateCourse(ctx, "MATH101", "Optimization", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.UpsertGlossaryTerm(ctx, course.ID, "Gradient", "梯度", ""); err != nil {
		t.Fatal(err)
	}
	eng, err := r.RecordTutorTopicOutcome(ctx, course.ID, "Gradient", "mastered", "")
	if err != nil {
		t.Fatal(err)
	}
	zh, err := r.RecordTutorTopicOutcome(ctx, course.ID, "梯度", "wrong", "混淆了变化率")
	if err != nil || zh.ID != eng.ID || zh.Attempts != 2 {
		t.Fatalf("bilingual mastery diverged: %+v, %v", zh, err)
	}
	overridden, err := r.UpdateTopicManualOverride(ctx, course.ID, "gradient", "force_weak")
	if err != nil || overridden.ID != eng.ID {
		t.Fatalf("manual override wrote a separate topic: %+v, %v", overridden, err)
	}
	exam, err := r.CreateMockExam(ctx, MockExam{CourseID: course.ID})
	if err != nil {
		t.Fatal(err)
	}
	_, evolved, err := r.RecordPracticeAttemptAndEvolve(ctx, PracticeAttempt{
		CourseID: course.ID, MockExamID: exam.ID, QuestionID: "q1", Outcome: "mastered",
		TopicTags: []string{"梯度", "gradient"},
	})
	if err != nil || len(evolved) != 1 || evolved[0].ID != eng.ID || evolved[0].Attempts != 3 {
		t.Fatalf("an attempt counted two labels for the same topic: %+v, %v", evolved, err)
	}
	if _, err := r.UpsertGlossaryTerm(ctx, course.ID, "Degree", "度", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.UpsertGlossaryTerm(ctx, course.ID, "Degree measure", "度", ""); err != nil {
		t.Fatal(err)
	}
	var previousID string
	for _, topic := range []string{"Degree", "度", "P(A)", "p(A)"} {
		row, err := r.RecordTutorTopicOutcome(ctx, course.ID, topic, "partial", "")
		if err != nil || row.ID == previousID || row.Attempts != 1 {
			t.Fatalf("ambiguous topic or formula was merged: %+v, %v", row, err)
		}
		previousID = row.ID
	}
	rows, err := r.ListTopicMastery(ctx, course.ID)
	if err != nil || len(rows) != 5 {
		t.Fatalf("unexpected mastery rows %+v, %v", rows, err)
	}
	if _, err := store.DB().ExecContext(ctx,
		"INSERT INTO topic_mastery (id, course_id, topic, updated_at) VALUES (?, ?, ?, '')",
		"legacy-caps", course.ID, "GRADIENT",
	); err != nil {
		t.Fatal(err)
	}
	if _, err := r.RecordTutorTopicOutcome(ctx, course.ID, "gradient", "partial", ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("a nonexact request should not pick between competing existing rows: %v", err)
	}
	caps, err := r.RecordTutorTopicOutcome(ctx, course.ID, "GRADIENT", "partial", "")
	if err != nil || caps.ID != "legacy-caps" || caps.Attempts != 1 {
		t.Fatalf("existing exact record was lost: %+v, %v", caps, err)
	}
	rows, err = r.ListTopicMastery(ctx, course.ID)
	if err != nil {
		t.Fatal(err)
	}
	key, err := r.MasteryTopicKeyForCourse(ctx, course.ID, rows)
	if err != nil || key("Gradient") == key("GRADIENT") {
		t.Fatalf("reading the competing legacy rows merged identities: %v", err)
	}
}

func TestMasteryReopenSameDay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reopen.db")
	var id string
	for i := 1; i <= 3; i++ {
		store, err := db.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		r := New(store)
		if i == 1 {
			c, err := r.CreateCourse(t.Context(), "FSRS", "FSRS", "")
			if err != nil {
				t.Fatal(err)
			}
			id = c.ID
		}
		row, err := r.RecordTutorTopicOutcome(t.Context(), id, "T", "mastered", "")
		store.Close()
		if err != nil || row.Attempts != i {
			t.Fatal(row, err)
		}
		due, e1 := time.Parse(time.RFC3339, row.NextReviewAt)
		last, e2 := time.Parse(time.RFC3339, row.LastPracticedAt)
		if e1 != nil || e2 != nil || due.Sub(last) > 72*time.Hour {
			t.Fatal(row)
		}
	}
}
