package repo

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

var ErrJobConflict = errors.New("任务状态已改变或当前操作不可用")

const jobFields = `id,job_type,target_id,state,progress_current,progress_total,checkpoint_json,error_code,created_at,updated_at,
 generation,lease_until_ms,retry_at_ms,attempts,input_revision,parameters_json,result_ref,pause_reason,dedupe_key IS NOT NULL`

func scanJob(row interface{ Scan(...any) error }) (Job, error) {
	var j Job
	err := row.Scan(&j.ID, &j.JobType, &j.TargetID, &j.State, &j.ProgressCurrent, &j.ProgressTotal, &j.CheckpointJSON, &j.ErrorCode, &j.CreatedAt, &j.UpdatedAt,
		&j.Generation, &j.LeaseUntilMS, &j.RetryAtMS, &j.Attempts, &j.InputRevision, &j.Parameters, &j.ResultRef, &j.PauseReason, &j.managed)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	return j, err
}

func (r *Repository) queryJobs(ctx context.Context, where string, args ...any) ([]Job, error) {
	rows, err := r.store.DB().QueryContext(ctx, "SELECT "+jobFields+" FROM jobs "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

func (r *Repository) GetJob(ctx context.Context, id string) (Job, error) {
	return scanJob(r.store.DB().QueryRowContext(ctx, "SELECT "+jobFields+" FROM jobs WHERE id=?", id))
}

// Parameters must contain only non-sensitive task options or local row IDs.
// A revision identifies the source snapshot, including the selected range.
type JobSpec struct {
	Type, Target, Revision, Parameters string
	Total                              int
}

func (r *Repository) EnqueueJob(ctx context.Context, spec JobSpec) (out Job, err error) {
	err = r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		var e error
		out, e = enqueueJob(ctx, tx, spec)
		return e
	})
	return
}

func enqueueJob(ctx context.Context, tx *sql.Tx, spec JobSpec) (Job, error) {
	if spec.Parameters == "" {
		spec.Parameters = "{}"
	}
	if spec.Type == "" || spec.Target == "" || spec.Revision == "" || spec.Total < 0 || len(spec.Parameters) > 65536 || !json.Valid([]byte(spec.Parameters)) {
		return Job{}, ErrInvalidInput
	}
	raw, _ := json.Marshal([]string{spec.Type, spec.Target, spec.Revision, spec.Parameters})
	key := fmt.Sprintf("%x", sha256.Sum256(raw))
	id, err := newUUID()
	if err != nil {
		return Job{}, err
	}
	now := nowRFC3339()
	_, err = tx.ExecContext(ctx, `INSERT INTO jobs(id,job_type,target_id,input_revision,parameters_json,dedupe_key,progress_total,created_at,updated_at)
 VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(dedupe_key) WHERE dedupe_key IS NOT NULL AND state IN ('queued','running','paused','awaiting_confirmation')
 DO NOTHING`, id, spec.Type, spec.Target, spec.Revision, spec.Parameters, key, spec.Total, now, now)
	if err != nil {
		return Job{}, err
	}
	return scanJob(tx.QueryRowContext(ctx, "SELECT "+jobFields+` FROM jobs WHERE dedupe_key=? AND state IN ('queued','running','paused','awaiting_confirmation')`, key))
}

func (r *Repository) DueJobs(ctx context.Context, kind string, limit int) ([]Job, error) {
	now := time.Now().UnixMilli()
	return r.queryJobs(ctx, `WHERE job_type=? AND dedupe_key IS NOT NULL AND
 ((state='queued' AND retry_at_ms<=?) OR (state='running' AND lease_until_ms<=?))
 ORDER BY created_at,id LIMIT ?`, kind, now, now, max(1, min(limit, 64)))
}

func (r *Repository) mutateJob(ctx context.Context, id string, mutate func(*sql.Tx, Job) error) (out Job, err error) {
	err = r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		read := func() (Job, error) {
			return scanJob(tx.QueryRowContext(ctx, "SELECT "+jobFields+" FROM jobs WHERE id=?", id))
		}
		current, err := read()
		if err != nil {
			return err
		}
		if err = mutate(tx, current); err != nil {
			return err
		}
		out, err = read()
		return err
	})
	return
}

func (r *Repository) ClaimJob(ctx context.Context, id string, ttl time.Duration) (Job, error) {
	if ttl < time.Millisecond || ttl > time.Hour {
		return Job{}, ErrInvalidInput
	}
	return r.mutateJob(ctx, id, func(tx *sql.Tx, j Job) error {
		now := time.Now()
		due := j.State == "queued" && j.RetryAtMS <= now.UnixMilli() || j.State == "running" && j.LeaseUntilMS <= now.UnixMilli()
		if !j.managed || !due {
			return ErrJobConflict
		}
		if j.JobType == SnapshotJob {
			if _, err := tx.ExecContext(ctx, `UPDATE snapshots SET processing_status='running' WHERE id=? AND job_id=?`, j.TargetID, j.ID); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE jobs SET state='running',generation=generation+1,attempts=attempts+1,
 lease_until_ms=?,retry_at_ms=0,error_code='',updated_at=? WHERE id=?`, now.Add(ttl).UnixMilli(), nowRFC3339(), id)
		return err
	})
}

type JobStep struct {
	State, Checkpoint, ResultRef, Reason string
	Progress                             int
	RetryAtMS                            int64
}

// Commit a step and its business writes in the same short transaction. No
// network operation runs inside apply. Each claim can commit only once.
func (r *Repository) CommitJobStep(ctx context.Context, lease Job, step JobStep, apply func(*sql.Tx) error) (Job, error) {
	switch step.State {
	case "done", "failed", "paused", "queued", "awaiting_confirmation":
	default:
		return Job{}, ErrInvalidInput
	}
	return r.mutateJob(ctx, lease.ID, func(tx *sql.Tx, j Job) error {
		if !j.managed || j.State != "running" || j.Generation != lease.Generation || j.LeaseUntilMS <= time.Now().UnixMilli() || j.InputRevision != lease.InputRevision || j.TargetID != lease.TargetID {
			return ErrJobConflict
		}
		if step.Checkpoint == "" {
			step.Checkpoint = j.CheckpointJSON
		}
		if !json.Valid([]byte(step.Checkpoint)) || step.Progress < j.ProgressCurrent || j.ProgressTotal > 0 && step.Progress > j.ProgressTotal {
			return ErrInvalidInput
		}
		if apply != nil {
			if err := apply(tx); err != nil {
				return err
			}
		}
		pause := ""
		if step.State == "paused" {
			pause = step.Reason
		}
		_, err := tx.ExecContext(ctx, `UPDATE jobs SET state=?,progress_current=?,checkpoint_json=?,result_ref=?,error_code=?,pause_reason=?,
 lease_until_ms=0,retry_at_ms=?,updated_at=? WHERE id=?`, step.State, step.Progress, step.Checkpoint, step.ResultRef, step.Reason, pause, step.RetryAtMS, nowRFC3339(), j.ID)
		return err
	})
}

func (r *Repository) ControlJob(ctx context.Context, id, action string) (Job, error) {
	return r.mutateJob(ctx, id, func(tx *sql.Tx, j Job) error {
		// Legacy repair workers cannot be interrupted until they adopt leases.
		if !j.managed && j.JobType != DocumentProcessingJob {
			return ErrJobConflict
		}
		state, reason := "", ""
		switch action {
		case "pause":
			if j.State == "paused" {
				return nil
			}
			if j.State != "queued" && j.State != "running" {
				return ErrJobConflict
			}
			state, reason = "paused", "user"
		case "resume":
			if j.State == "queued" {
				return nil
			}
			budget := j.PauseReason == ErrMonthlyLimit.Error() || j.PauseReason == ErrUnknownRate.Error() || j.PauseReason == ErrBudgetUnavailable.Error()
			translation := j.JobType == SubtitleJob && (j.PauseReason == "missing_credentials" || j.PauseReason == "translation_unavailable")
			media := j.JobType == MediaJob && j.PauseReason == "insufficient_storage"
			if j.State != "paused" || j.JobType != RepairJob && j.PauseReason != "" && j.PauseReason != "user" && !budget && !translation && !media {
				return ErrJobConflict
			}
			state = "queued"
		case "cancel":
			if j.State == "cancelled" {
				return nil
			}
			if j.State != "queued" && j.State != "running" && j.State != "paused" && j.State != "awaiting_confirmation" {
				return ErrJobConflict
			}
			state = "cancelled"
		default:
			return ErrInvalidInput
		}
		if j.JobType == SnapshotJob {
			if _, err := tx.ExecContext(ctx, `UPDATE snapshots SET processing_status=?,error_code='' WHERE job_id=?`, state, j.ID); err != nil {
				return err
			}
		}
		if j.JobType == DocumentProcessingJob {
			if _, err := tx.ExecContext(ctx, `UPDATE document_page_tasks SET state='queued',lease_until_ms=0,lease_token='',retry_at_ms=0 WHERE document_id=? AND state='running'`, j.TargetID); err != nil {
				return err
			}
			if action == "cancel" {
				if _, err := tx.ExecContext(ctx, `UPDATE document_page_tasks SET state='cancelled' WHERE document_id=? AND generation>0 AND state='queued'`, j.TargetID); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE documents SET parse_status='ready' WHERE id=? AND parse_status='partial' AND NOT EXISTS(SELECT 1 FROM document_page_tasks WHERE document_id=? AND state='queued')`, j.TargetID, j.TargetID); err != nil {
					return err
				}
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE jobs SET state=?,generation=generation+1,pause_reason=?,error_code='',
 lease_until_ms=0,retry_at_ms=0,updated_at=? WHERE id=?`, state, reason, nowRFC3339(), id)
		return err
	})
}
