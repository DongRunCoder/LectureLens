package rsi

import (
	"context"
	"database/sql"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

type Accent struct {
	ID         string  `json:"id"`
	CourseID   string  `json:"course_id"`
	Original   string  `json:"original"`
	Correction string  `json:"correction"`
	Frequency  int     `json:"frequency"`
	Confidence float64 `json:"confidence"`
	Context    string  `json:"context"`
	Status     string  `json:"status"`
	Revision   int     `json:"revision"`
}

func (e *Engine) Accents(ctx context.Context, courseID string) ([]Accent, error) {
	rows, err := e.store.DB().QueryContext(ctx, `SELECT id,course_id,original,correction,frequency,confidence,context,status,revision FROM accent_corrections
 WHERE (?='' OR course_id=?) AND frequency>0 ORDER BY frequency DESC,updated_at DESC,id`, courseID, courseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Accent{}
	for rows.Next() {
		var a Accent
		if err := rows.Scan(&a.ID, &a.CourseID, &a.Original, &a.Correction, &a.Frequency, &a.Confidence, &a.Context, &a.Status, &a.Revision); err != nil {
			return nil, err
		}
		items = append(items, a)
	}
	return items, rows.Err()
}
func (e *Engine) DecideAccent(ctx context.Context, id string, expected, restore int, rollback bool) error {
	return e.store.WriteTx(ctx, func(tx *sql.Tx) error {
		state := "confirmed"
		if rollback {
			state = "disabled"
			if restore > 0 {
				if err := tx.QueryRowContext(ctx, "SELECT status FROM accent_history WHERE correction_id=? AND revision=?", id, restore).Scan(&state); err != nil {
					return repo.ErrNotFound
				}
			}
		}
		res, err := tx.ExecContext(ctx, `UPDATE accent_corrections SET status=?,revision=revision+1,updated_at=datetime('now')
 WHERE id=? AND frequency>0 AND (?=0 OR revision=?)`, state, id, expected, expected)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			var exists bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM accent_corrections WHERE id=?)", id).Scan(&exists); err != nil {
				return err
			}
			if exists {
				return repo.ErrRepairRevisionConflict
			}
			return repo.ErrNotFound
		}
		return nil
	})
}
