package repo

import (
	"database/sql"
	"errors"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestJobClaimAndCommitFencedByGeneration(t *testing.T) {
	r := openTestRepo(t)
	ctx := t.Context()
	spec := JobSpec{Type: "fixture", Target: "lecture", Revision: "v1", Total: 2}
	first, err := r.EnqueueJob(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.EnqueueJob(ctx, spec)
	if err != nil || first.ID != second.ID {
		t.Fatal(second, err)
	}
	spec.Target = "other"
	other, err := r.EnqueueJob(ctx, spec)
	if err != nil || other.ID == first.ID {
		t.Fatal(other, err)
	}
	var wg sync.WaitGroup
	claims := make(chan Job, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			j, e := r.ClaimJob(ctx, first.ID, time.Minute)
			if e == nil {
				claims <- j
			} else if !errors.Is(e, ErrJobConflict) {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	close(claims)
	if len(claims) != 1 {
		t.Fatal("claim winners", len(claims))
	}
	claimed := <-claims
	next, err := r.CommitJobStep(ctx, claimed, JobStep{State: "queued", Progress: 1, Checkpoint: "{\"page\":1}"}, nil)
	if err != nil || next.ProgressCurrent != 1 {
		t.Fatal(next, err)
	}
	claimed, err = r.ClaimJob(ctx, first.ID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.ControlJob(ctx, first.ID, "pause"); err != nil {
		t.Fatal(err)
	}
	if _, err = r.ControlJob(ctx, first.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	latest, err := r.ClaimJob(ctx, first.ID, time.Minute)
	if err != nil || latest.Generation <= claimed.Generation || latest.CheckpointJSON != next.CheckpointJSON {
		t.Fatal(latest, err)
	}
	writes := 0
	save := func(tx *sql.Tx) error { writes++; return nil }
	if _, err = r.CommitJobStep(ctx, claimed, JobStep{State: "done", Progress: 2}, save); !errors.Is(err, ErrJobConflict) || writes != 0 {
		t.Fatal("stale write", err)
	}
	if _, err = r.ControlJob(ctx, first.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	if _, err = r.CommitJobStep(ctx, latest, JobStep{State: "done", Progress: 2}, save); !errors.Is(err, ErrJobConflict) || writes != 0 {
		t.Fatal("late write", err)
	}
	if j, err := r.GetJob(ctx, other.ID); err != nil || j.State != "queued" {
		t.Fatal(j, err)
	}
}

func TestJobExpiryRollbackAndConfirmation(t *testing.T) {
	r := openTestRepo(t)
	ctx := t.Context()
	j, err := r.EnqueueJob(ctx, JobSpec{Type: "fixture", Target: "a", Revision: "1", Total: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.ClaimJob(ctx, j.ID, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err = r.store.DB().Exec("UPDATE jobs SET lease_until_ms=1"); err != nil {
		t.Fatal(err)
	}
	lease, err := r.ClaimJob(ctx, j.ID, time.Minute)
	if err != nil || lease.Attempts != 2 {
		t.Fatal(lease, err)
	}
	step := JobStep{State: "awaiting_confirmation"}
	if _, err = r.CommitJobStep(ctx, lease, step, func(tx *sql.Tx) error { return errors.New("interrupted") }); err == nil {
		t.Fatal("expected rollback")
	}
	if _, err = r.CommitJobStep(ctx, lease, step, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = r.ControlJob(ctx, j.ID, "resume"); !errors.Is(err, ErrJobConflict) {
		t.Fatal("bypassed confirmation")
	}
	items, err := r.ListIncompleteJobs(ctx)
	if err != nil || len(items) != 1 || items[0].State != "awaiting_confirmation" {
		t.Fatal(items, err)
	}
}

func TestJobDurableCheckpointAndSinglePublication(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "jobs.db")
	store, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	r := New(store)
	spec := JobSpec{Type: "fixture", Target: "lesson", Revision: "v1", Total: 2}
	job, err := r.EnqueueJob(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := r.ClaimJob(ctx, job.ID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.CommitJobStep(ctx, lease, JobStep{Progress: 1, Checkpoint: `{"done":1}`, State: "queued"}, nil); err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r = New(store)
	due, err := r.DueJobs(ctx, "fixture", 10)
	if err != nil || len(due) != 1 || due[0].CheckpointJSON != `{"done":1}` {
		t.Fatal(due, err)
	}
	lease, err = r.ClaimJob(ctx, job.ID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	var writes int
	finish := func() error {
		_, err := r.CommitJobStep(ctx, lease, JobStep{Progress: 2, ResultRef: "paper", State: "done"}, func(*sql.Tx) error { writes++; return nil })
		return err
	}
	if finish() != nil || !errors.Is(finish(), ErrJobConflict) || writes != 1 {
		t.Fatal(writes)
	}
	due, err = r.DueJobs(ctx, "fixture", 10)
	if err != nil || len(due) != 0 {
		t.Fatal(due, err)
	}
}
