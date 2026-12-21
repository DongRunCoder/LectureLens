package repo

import (
	"context"
	"database/sql"
)

// Retain the privacy choice across disconnects, mixed chunks, and restarts.
// Explicit switches back to a cloud provider apply only to subsequent audio.
func (r *Repository) SetLocalASR(ctx context.Context, id string, start int64, local bool) error {
	return r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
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
