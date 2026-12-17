package repo

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

func (r *Repository) ApplySegmentRepair(
	ctx context.Context,
	segmentID, slidePageID, repairedText, zhTranslation, diffJSON string,
	confidence float64,
) error {
	if diffJSON == "" {
		diffJSON = "[]"
	}
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		var pageArg any
		if strings.TrimSpace(slidePageID) != "" {
			pageArg = slidePageID
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE transcript_segments
			SET slide_page_id = COALESCE(?, slide_page_id),
			    repaired_text = ?,
			    zh_translation = CASE WHEN ? != '' THEN ? ELSE zh_translation END,
			    repair_diff_json = ?,
			    repair_confidence = ?
			WHERE id = ?`, pageArg, repairedText, zhTranslation, zhTranslation, diffJSON, confidence, segmentID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if zhTranslation != "" {
			_, err = tx.ExecContext(ctx, `UPDATE transcript_fts SET repaired_text = ?, zh_translation = ? WHERE segment_id = ?`,
				repairedText, zhTranslation, segmentID)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE transcript_fts SET repaired_text = ? WHERE segment_id = ?`,
				repairedText, segmentID)
		}
		return err
	})
}

func (r *Repository) RevertSegmentRepair(ctx context.Context, segmentID string) error {
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE transcript_segments
			SET repaired_text = '', repair_diff_json = '[]', repair_confidence = 1.0, is_user_verified = 1
			WHERE id = ?`, segmentID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		_, err = tx.ExecContext(ctx, `UPDATE transcript_fts SET repaired_text = '' WHERE segment_id = ?`, segmentID)
		return err
	})
}

func (r *Repository) VerifySegmentRepair(ctx context.Context, segmentID string) error {
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE transcript_segments SET is_user_verified = 1 WHERE id = ?`, segmentID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (r *Repository) UpdateLectureSummary(ctx context.Context, lectureID, summaryMarkdown string) error {
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE lectures SET summary_markdown = ?, updated_at = ? WHERE id = ?`,
			summaryMarkdown, nowRFC3339(), lectureID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (r *Repository) GetLectureSummary(ctx context.Context, lectureID string) (string, error) {
	var summary string
	err := r.store.DB().QueryRowContext(ctx, `SELECT summary_markdown FROM lectures WHERE id = ?`, lectureID).Scan(&summary)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return summary, err
}

func (r *Repository) SetLectureAutoDelete(ctx context.Context, lectureID string, autoDelete bool) error {
	val := 0
	if autoDelete {
		val = 1
	}
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE lectures SET audio_auto_delete = ?, updated_at = ? WHERE id = ?`, val, nowRFC3339(), lectureID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (r *Repository) FindLatestJob(ctx context.Context, jobType, targetID string) (Job, bool, error) {
	var j Job
	err := r.store.DB().QueryRowContext(ctx, `
		SELECT id, job_type, target_id, state, progress_current, progress_total, checkpoint_json, error_code, created_at, updated_at
		FROM jobs WHERE job_type = ? AND target_id = ?
		ORDER BY updated_at DESC LIMIT 1`, jobType, targetID).Scan(
		&j.ID, &j.JobType, &j.TargetID, &j.State, &j.ProgressCurrent, &j.ProgressTotal, &j.CheckpointJSON, &j.ErrorCode, &j.CreatedAt, &j.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, false, nil
	}
	if err != nil {
		return Job{}, false, err
	}
	return j, true, nil
}
