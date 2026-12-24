package repo

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const RepairJob = "ppt_repair"

func (r *Repository) ScheduleRepair(ctx context.Context, spec JobSpec, immediate bool) (out Job, err error) {
	lecture, _, _ := strings.Cut(spec.Target, ":")
	err = r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		other, e := scanJob(tx.QueryRowContext(ctx, "SELECT "+jobFields+` FROM jobs WHERE job_type=? AND instr(target_id,?||':')=1 AND state IN ('queued','running','paused') AND dedupe_key IS NOT NULL ORDER BY rowid DESC LIMIT 1`, RepairJob, lecture))
		if e != nil && !errors.Is(e, ErrNotFound) {
			return e
		}
		if e == nil {
			same := other.TargetID == spec.Target && other.InputRevision == spec.Revision && other.Parameters == spec.Parameters
			if other.State == "running" || other.State == "queued" {
				if !immediate && same {
					out = other
					return nil
				}
				return ErrJobConflict
			}
			if !same {
				if _, err := tx.ExecContext(ctx, `UPDATE jobs SET state='cancelled',generation=generation+1,error_code='superseded' WHERE id=?`, other.ID); err != nil {
					return err
				}
			}
		}
		out, e = enqueueJob(ctx, tx, spec)
		if e != nil {
			return e
		}
		state, until := "queued", int64(0)
		if immediate {
			state = "running"
			until = time.Now().Add(time.Hour).UnixMilli()
		}
		_, e = tx.ExecContext(ctx, `UPDATE jobs SET state=?,lease_until_ms=?,generation=generation+1,attempts=attempts+?,pause_reason='',error_code='',updated_at=? WHERE id=?`, state, until, immediate, nowRFC3339(), out.ID)
		if e != nil {
			return e
		}
		out, e = scanJob(tx.QueryRowContext(ctx, "SELECT "+jobFields+" FROM jobs WHERE id=?", out.ID))
		return e
	})
	return
}

func (r *Repository) SaveRepairPage(ctx context.Context, j Job, repairs []SegmentRepair, current int, checkpoint string) error {
	return r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		if err := CheckBatch(ctx, tx); err != nil {
			return err
		}
		for _, change := range repairs {
			if err := applySegmentRepair(ctx, tx, change); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `UPDATE jobs SET progress_current=?,checkpoint_json=?,updated_at=?,lease_until_ms=? WHERE id=? AND generation=? AND state='running'`, current, checkpoint, nowRFC3339(), time.Now().Add(time.Hour).UnixMilli(), j.ID, j.Generation)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrJobConflict
		}
		return nil
	})
}
func (r *Repository) RepairVersions(ctx context.Context, lecture, document string) (l, d int64, err error) {
	err = r.store.DB().QueryRowContext(ctx, `SELECT l.index_revision,d.index_revision FROM lectures l JOIN documents d ON l.course_id=d.course_id WHERE l.id=? AND d.id=?`, lecture, document).Scan(&l, &d)
	return
}
