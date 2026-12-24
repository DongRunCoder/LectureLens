package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

const MinSafeRepairConfidence = 0.70

var ErrRepairRevisionConflict = errors.New("transcript repair revision changed")

type SegmentRepair struct {
	SegmentID        string
	SlidePageID      string
	RepairedText     string
	ZhTranslation    string
	DiffJSON         string
	Confidence       float64
	ExpectedRevision *int64
}

func (r *Repository) ApplySegmentRepair(
	ctx context.Context, segmentID, slidePageID, repairedText, zhTranslation, diffJSON string, confidence float64,
) error {
	return r.ApplySegmentRepairs(ctx, []SegmentRepair{{
		SegmentID: segmentID, SlidePageID: slidePageID, RepairedText: repairedText,
		ZhTranslation: zhTranslation, DiffJSON: diffJSON, Confidence: confidence,
	}})
}

func (r *Repository) ApplySegmentRepairs(ctx context.Context, repairs []SegmentRepair) error {
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		for _, repair := range repairs {
			if err := applySegmentRepair(ctx, tx, repair); err != nil {
				return err
			}
		}
		return nil
	})
}

func applySegmentRepair(ctx context.Context, tx *sql.Tx, repair SegmentRepair) error {
	segmentID, slidePageID := repair.SegmentID, repair.SlidePageID
	repairedText, zhTranslation := repair.RepairedText, repair.ZhTranslation
	diffJSON, confidence := repair.DiffJSON, repair.Confidence
	if diffJSON == "" {
		diffJSON = "[]"
	}
	var pageArg any
	if strings.TrimSpace(slidePageID) != "" {
		pageArg = slidePageID
	}
	var previousText, previousRepairZh string
	var verified bool
	var revision int64
	err := tx.QueryRowContext(ctx, `SELECT repaired_text, repair_zh_translation, repair_revision,is_user_verified FROM transcript_segments WHERE id = ?`, segmentID).
		Scan(&previousText, &previousRepairZh, &revision, &verified)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if repair.ExpectedRevision != nil && revision != *repair.ExpectedRevision {
		return ErrRepairRevisionConflict
	}
	if verified {
		return ErrRepairRevisionConflict
	}
	baseZh, repairZh := "", zhTranslation
	if repairedText == "" {
		baseZh, repairZh = zhTranslation, ""
	} else if repairZh == "" && repairedText == previousText {
		repairZh = previousRepairZh
	}
	changed := previousText != repairedText || previousRepairZh != repairZh
	res, err := tx.ExecContext(ctx, `
			UPDATE transcript_segments
			SET slide_page_id = COALESCE(?, slide_page_id),
			    repaired_text = ?,
			    zh_translation = COALESCE(NULLIF(?, ''), zh_translation),
			    repair_zh_translation = ?,
			    repair_diff_json = ?,
			    repair_confidence = ?,
			    repair_revision = repair_revision + ?,
			    is_user_verified = CASE WHEN ? THEN 0 ELSE is_user_verified END
			WHERE id = ?`, pageArg, repairedText, baseZh, repairZh, diffJSON, confidence, changed, changed, segmentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *Repository) AlignTranscriptSegments(ctx context.Context, alignment map[string]string) error {
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		if err := CheckBatch(ctx, tx); err != nil {
			return err
		}
		for segmentID, pageID := range alignment {
			result, err := tx.ExecContext(ctx, `UPDATE transcript_segments SET slide_page_id=NULLIF(?,''),off_slide=? WHERE id=?`, pageID, pageID == "", segmentID)
			if err != nil {
				return err
			}
			if n, _ := result.RowsAffected(); n == 0 {
				return ErrNotFound
			}
		}
		return nil
	})
}

func (r *Repository) RevertSegmentRepair(ctx context.Context, segmentID string, revision int64) error {
	return r.decideSegmentRepair(ctx, segmentID, revision, `
		UPDATE transcript_segments
		SET repaired_text = '', repair_zh_translation = '', repair_diff_json = '[]',
		    repair_confidence = 1.0, is_user_verified = 0, repair_revision = repair_revision + 1
		WHERE id = ? AND repair_revision = ? AND repaired_text != ''`)
}

func (r *Repository) VerifySegmentRepair(ctx context.Context, segmentID string, revision int64) error {
	return r.decideSegmentRepair(ctx, segmentID, revision, `
		UPDATE transcript_segments SET is_user_verified = 1
		WHERE id = ? AND repair_revision = ? AND repaired_text != ''`)
}

func (r *Repository) decideSegmentRepair(ctx context.Context, segmentID string, revision int64, statement string) error {
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, statement, segmentID, revision)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return learnAccent(ctx, tx, segmentID)
		}
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM transcript_segments WHERE id = ?)`, segmentID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrNotFound
		}
		return ErrRepairRevisionConflict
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

func (r *Repository) CompleteLectureRepair(ctx context.Context, lectureID, jobID string, pageCount int, summary, checkpoint string, versions ...int64) error {
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		if err := CheckBatch(ctx, tx); err != nil {
			return err
		}
		if len(versions) == 2 {
			var valid bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM documents d JOIN lectures l ON d.course_id=l.course_id JOIN jobs j ON j.target_id=l.id||':'||d.id WHERE j.id=? AND l.index_revision=? AND d.index_revision=?)`, jobID, versions[0], versions[1]).Scan(&valid); err != nil {
				return err
			}
			if !valid {
				return ErrRepairRevisionConflict
			}
		}
		now := nowRFC3339()
		lecture, err := tx.ExecContext(ctx, `
			UPDATE lectures SET status = 'repaired', summary_markdown = ?, summary_structured='{}',summary_job_id=?,summary_revision=summary_revision+1,updated_at = ?
			WHERE id = ? AND status != 'recording'`, summary, jobID, now, lectureID)
		if err != nil {
			return err
		}
		if n, _ := lecture.RowsAffected(); n != 1 {
			return ErrNotFound
		}
		job, err := tx.ExecContext(ctx, `
			UPDATE jobs SET state = 'done', lease_until_ms=0, result_ref=?, progress_current = ?, progress_total = ?, checkpoint_json = ?, error_code = '', updated_at = ?
			WHERE id = ?`, lectureID, pageCount, pageCount, checkpoint, now, jobID)
		if err != nil {
			return err
		}
		if n, _ := job.RowsAffected(); n != 1 {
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
	j, err := scanJob(r.store.DB().QueryRowContext(ctx, "SELECT "+jobFields+` FROM jobs WHERE job_type=? AND target_id=? ORDER BY updated_at DESC,id DESC LIMIT 1`, jobType, targetID))
	if errors.Is(err, ErrNotFound) {
		return Job{}, false, nil
	}
	if err != nil {
		return Job{}, false, err
	}
	return j, true, nil
}

func (r *Repository) EditSegment(ctx context.Context, id string, revision int64, text string) error {
	value, err := cleanText(text, 4000, true)
	if err != nil || revision < 0 {
		return ErrInvalidInput
	}
	return r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		var raw string
		var current int64
		err := tx.QueryRowContext(ctx, `SELECT raw_text,repair_revision FROM transcript_segments WHERE id=?`, id).Scan(&raw, &current)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if current != revision {
			return ErrRepairRevisionConflict
		}
		diff, _ := json.Marshal([]map[string]string{{"from": raw, "to": value, "reason": "人工编辑"}})
		// A verified-to-verified edit does not trip the existing revoke trigger.
		if _, err = tx.ExecContext(ctx, `DELETE FROM accent_examples WHERE segment_id=?`, id); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE transcript_segments SET repaired_text=?,zh_translation='',repair_zh_translation='',
            repair_diff_json=?,repair_confidence=1,is_user_verified=1,repair_revision=repair_revision+1
            WHERE id=? AND repair_revision=?`, value, string(diff), id, revision)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrRepairRevisionConflict
		}
		if _, err = tx.ExecContext(ctx, `UPDATE audio_chunks SET translation_pending=0 WHERE id=(SELECT chunk_id FROM transcript_segments WHERE id=?)
            AND NOT EXISTS(SELECT 1 FROM transcript_segments WHERE chunk_id=audio_chunks.id AND zh_translation='' AND is_user_verified=0)`, id); err != nil {
			return err
		}
		return learnAccent(ctx, tx, id)
	})
}
