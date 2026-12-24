package repo

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
)

// Retain the privacy choice across disconnects, mixed chunks, and restarts.
// Explicit switches back to a cloud provider apply only to subsequent audio.
func (r *Repository) SetLocalASR(ctx context.Context, id string, start int64, local bool) error {
	return r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		if local {
			if _, err := tx.ExecContext(ctx, `UPDATE lecture_captures SET local_only=1 WHERE lecture_id=? AND state IN ('active','paused')`, id); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO lecture_asr_preferences(lecture_id,start_ms,local_only) VALUES(?,?,?)
 ON CONFLICT(lecture_id,start_ms) DO UPDATE SET local_only=excluded.local_only`, id, start, local)
		return err
	})
}
func (r *Repository) LocalASROnly(ctx context.Context, id string, start, end int64) (bool, error) {
	var private bool
	err := r.store.DB().QueryRowContext(ctx, `SELECT COALESCE((SELECT local_only FROM lecture_asr_preferences
 WHERE lecture_id=? AND start_ms<=? ORDER BY start_ms DESC LIMIT 1),0) OR EXISTS(
 SELECT 1 FROM lecture_asr_preferences WHERE lecture_id=? AND start_ms>? AND start_ms<? AND local_only=1)`, id, start, id, start, end).Scan(&private)
	return private, err
}

type Capture struct {
	ID                 string
	Local, Paused      bool
	StartMS, ThroughMS int64
}

var validCaptureID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// Persist the privacy decision with the transition to recording. An interrupted
// generation may reconnect; it may never relax a prior local-only choice.
func (r *Repository) BeginCapture(ctx context.Context, id, requested string, local *bool, paused bool) (out Capture, err error) {
	if requested != "" && !validCaptureID.MatchString(requested) {
		return out, ErrInvalidInput
	}
	out.ID = requested
	if out.ID == "" {
		out.ID, err = newUUID()
		if err != nil {
			return
		}
	}
	err = r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		var duration int64
		if err := tx.QueryRowContext(ctx, "SELECT duration_ms FROM lectures WHERE id=?", id).Scan(&duration); err != nil {
			return err
		}
		var owner, state string
		e := tx.QueryRowContext(ctx, `SELECT lecture_id,start_ms,through_ms,local_only,state FROM lecture_captures WHERE capture_id=?`, out.ID).Scan(&owner, &out.StartMS, &out.ThroughMS, &out.Local, &state)
		fresh := errors.Is(e, sql.ErrNoRows)
		if !fresh {
			if e != nil {
				return e
			}
			if owner != id || state != "interrupted" && state != "paused_interrupted" {
				return ErrJobConflict
			}
			paused = paused || state == "paused_interrupted"
		} else {
			out.StartMS = duration
			out.ThroughMS = duration
			if local == nil {
				if err := tx.QueryRowContext(ctx, `SELECT coalesce((SELECT local_only FROM lecture_asr_preferences WHERE lecture_id=? AND start_ms<=? ORDER BY start_ms DESC LIMIT 1),0)`, id, duration).Scan(&out.Local); err != nil {
					return err
				}
			}
		}
		out.Local = out.Local || local != nil && *local
		out.Paused = paused
		state = "active"
		if paused {
			state = "paused"
		}
		if _, e := tx.ExecContext(ctx, `INSERT INTO lecture_captures(capture_id,lecture_id,start_ms,through_ms,state,local_only,created_at)
 VALUES(?,?,?,?,?,?,?) ON CONFLICT(capture_id) DO UPDATE SET state=excluded.state,local_only=excluded.local_only`, out.ID, id, out.StartMS, out.ThroughMS, state, out.Local, nowRFC3339()); e != nil {
			return e
		}
		if local != nil || out.Local {
			if _, e := tx.ExecContext(ctx, `INSERT INTO lecture_asr_preferences(lecture_id,start_ms,local_only) VALUES(?,?,?) ON CONFLICT(lecture_id,start_ms) DO UPDATE SET local_only=excluded.local_only`, id, duration, out.Local); e != nil {
				return e
			}
		}
		_, e = tx.ExecContext(ctx, `UPDATE lectures SET status='recording',updated_at=? WHERE id=?`, nowRFC3339(), id)
		return e
	})
	return
}
func (r *Repository) TransitionCapture(ctx context.Context, id, capture, state string, through int64) error {
	if state != "paused" && state != "active" && state != "stopped" {
		return ErrInvalidInput
	}
	return r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE lecture_captures SET state=?,through_ms=max(through_ms,?) WHERE lecture_id=? AND capture_id=? AND state IN ('paused','active')`, state, through, id, capture)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrJobConflict
		}
		if state == "stopped" {
			_, err = tx.ExecContext(ctx, `UPDATE lectures SET status='recorded',duration_ms=max(duration_ms,?),updated_at=? WHERE id=?`, through, nowRFC3339(), id)
		}
		return err
	})
}

func (r *Repository) BindChunk(ctx context.Context, c *AudioChunk) error {
	if c.CaptureID != "" && !validCaptureID.MatchString(c.CaptureID) {
		return ErrInvalidInput
	}
	return bindChunk(ctx, r.store.DB(), c)
}
func bindChunk(ctx context.Context, q documentScopeQuery, c *AudioChunk) error {
	var state string
	var local bool
	var start, through int64
	err := q.QueryRowContext(ctx, `SELECT capture_id,state,local_only,start_ms,through_ms FROM lecture_captures WHERE lecture_id=? AND
 ((?!='' AND capture_id=?) OR (?='' AND start_ms<=? AND state IN ('active','paused'))) ORDER BY start_ms DESC LIMIT 1`, c.LectureID, c.CaptureID, c.CaptureID, c.CaptureID, c.StartMS).Scan(&c.CaptureID, &state, &local, &start, &through)
	if errors.Is(err, sql.ErrNoRows) {
		if c.CaptureID != "" {
			return ErrJobConflict
		}
		return nil
	}
	if err != nil {
		return err
	}
	if start > c.StartMS || ((state == "paused" || state == "paused_interrupted" || state == "stopped") && c.EndMS > through) {
		return ErrJobConflict
	}
	c.AudioLocalOnly = c.AudioLocalOnly || local
	return nil
}
