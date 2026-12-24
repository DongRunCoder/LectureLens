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

const (
	MockJob  = "mock_exam"
	IndexJob = "rag_index"
)

// ScheduleBatch serializes admission with other producers for this course.
// Synchronous callers take the lease in this same transaction.
func (r *Repository) ScheduleBatch(ctx context.Context, spec JobSpec, immediate bool) (out Job, err error) {
	if spec.Type != MockJob && spec.Type != IndexJob {
		return out, ErrInvalidInput
	}
	var opts struct {
		RequestID string `json:"request_id"`
		Chain     string `json:"auto_chain"`
	}
	if spec.Parameters == "" {
		spec.Parameters = "{}"
	}
	if json.Unmarshal([]byte(spec.Parameters), &opts) != nil || len(opts.RequestID) > 128 {
		return out, ErrInvalidInput
	}
	err = r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		var updated string
		if e := tx.QueryRowContext(ctx, "SELECT updated_at FROM courses WHERE id=?", spec.Target).Scan(&updated); e != nil {
			if errors.Is(e, sql.ErrNoRows) {
				return ErrNotFound
			}
			return e
		}
		if opts.RequestID != "" {
			previous, e := scanJob(tx.QueryRowContext(ctx, "SELECT "+jobFields+` FROM jobs WHERE job_type=? AND target_id=? AND json_extract(parameters_json,'$.request_id')=? ORDER BY rowid DESC LIMIT 1`, spec.Type, spec.Target, opts.RequestID))
			if e == nil {
				if previous.Parameters != spec.Parameters || immediate {
					return ErrJobConflict
				}
				out = previous
				return nil
			}
			if !errors.Is(e, ErrNotFound) {
				return e
			}
		}
		current, e := scanJob(tx.QueryRowContext(ctx, "SELECT "+jobFields+` FROM jobs WHERE job_type=? AND target_id=? AND state IN ('queued','running','paused','awaiting_confirmation') LIMIT 1`, spec.Type, spec.Target))
		if e == nil {
			if !immediate && (opts.Chain != "" || current.Parameters == spec.Parameters) {
				out = current
				return nil
			}
			return ErrJobConflict
		}
		if !errors.Is(e, ErrNotFound) {
			return e
		}
		if opts.Chain != "" {
			var sources string
			e = tx.QueryRowContext(ctx, `SELECT coalesce(group_concat(id||':'||index_revision, '/'),'') FROM (
 SELECT id,index_revision FROM documents WHERE course_id=?1 AND is_active=1 UNION ALL
 SELECT id,index_revision FROM lectures WHERE course_id=?1 ORDER BY id)`, spec.Target).Scan(&sources)
			if e != nil {
				return e
			}
			spec.Revision = fmt.Sprintf("%x", sha256.Sum256([]byte(opts.Chain+"/"+sources)))
			last, e := scanJob(tx.QueryRowContext(ctx, "SELECT "+jobFields+` FROM jobs WHERE job_type=? AND target_id=? ORDER BY rowid DESC LIMIT 1`, spec.Type, spec.Target))
			if e == nil && last.InputRevision == spec.Revision && last.State == "cancelled" {
				out = last
				return nil
			}
			if e != nil && !errors.Is(e, ErrNotFound) {
				return e
			}
		} else {
			spec.Revision = updated
		}
		out, e = enqueueJob(ctx, tx, spec)
		if e != nil || !immediate {
			return e
		}
		if _, e := tx.ExecContext(ctx, `UPDATE jobs SET state='running',generation=generation+1,attempts=attempts+1,lease_until_ms=? WHERE id=?`, time.Now().Add(time.Hour).UnixMilli(), out.ID); e != nil {
			return e
		}
		out, e = scanJob(tx.QueryRowContext(ctx, "SELECT "+jobFields+" FROM jobs WHERE id=?", out.ID))
		return e
	})
	return
}

type batchContext struct {
	lease   Job
	publish func(Job)
}
type batchKey struct{}

func WithBatch(ctx context.Context, j Job, publish func(Job)) context.Context {
	return context.WithValue(ctx, batchKey{}, batchContext{j, publish})
}

// A stale lease must roll back the business transaction too.
func FinishBatchTx(ctx context.Context, tx *sql.Tx, kind, course, ref string) error {
	b, ok := ctx.Value(batchKey{}).(batchContext)
	if !ok {
		return nil
	}
	j := b.lease
	if j.JobType != kind || j.TargetID != course {
		return ErrJobConflict
	}
	res, e := tx.ExecContext(ctx, `UPDATE jobs SET state='done',progress_current=progress_total,result_ref=?,lease_until_ms=0,updated_at=? WHERE id=? AND generation=? AND state='running' AND lease_until_ms>?`, ref, nowRFC3339(), j.ID, j.Generation, time.Now().UnixMilli())
	if e != nil {
		return e
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrJobConflict
	}
	return nil
}

func CheckBatch(ctx context.Context, reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b, ok := ctx.Value(batchKey{}).(batchContext)
	if !ok {
		return nil
	}
	var current bool
	if e := reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM jobs WHERE id=? AND state='running' AND generation=? AND lease_until_ms>?)`, b.lease.ID, b.lease.Generation, time.Now().UnixMilli()).Scan(&current); e != nil {
		return e
	}
	if !current {
		return ErrJobConflict
	}
	return nil
}
func (r *Repository) ReportBatchProgress(ctx context.Context, percent int) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	b, ok := ctx.Value(batchKey{}).(batchContext)
	if !ok {
		return nil
	}
	if e := r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		if e := CheckBatch(ctx, tx); e != nil {
			return e
		}
		_, e := tx.ExecContext(ctx, `UPDATE jobs SET progress_current=max(progress_current,?),lease_until_ms=?,updated_at=? WHERE id=?`, min(percent, 99), time.Now().Add(time.Hour).UnixMilli(), nowRFC3339(), b.lease.ID)
		return e
	}); e != nil {
		return e
	}
	if b.publish != nil {
		if latest, e := r.GetJob(ctx, b.lease.ID); e == nil {
			b.publish(latest)
		}
	}
	return nil
}
