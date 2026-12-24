package repo

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

const SubtitleJob = "subtitle_translation"

type SubtitleImport struct {
	ID        string              `json:"import_id"`
	JobID     string              `json:"job_id"`
	Count     int                 `json:"imported_count"`
	Segments  []TranscriptSegment `json:"segments"`
	Duplicate bool                `json:"duplicate"`
}

func (r *Repository) ImportSubtitles(ctx context.Context, lecture, request, mode, replace string, translate bool, items []TranscriptSegment) (out SubtitleImport, err error) {
	if mode == "" {
		mode = "append"
	}
	if len(items) == 0 || len(request) > 128 || len(replace) > 128 || mode != "append" && mode != "replace" || (mode == "replace") != (replace != "") {
		return out, ErrInvalidInput
	}
	raw, _ := json.Marshal(items)
	hash := fmt.Sprintf("%x", sha256.Sum256(raw))
	if request == "" {
		request, err = newUUID()
		if err != nil {
			return
		}
	}
	err = r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		var status string
		if err := tx.QueryRowContext(ctx, "SELECT status FROM lectures WHERE id=?", lecture).Scan(&status); err != nil {
			return err
		}
		if status == "recording" {
			return ErrRecordingActive
		}
		var prevHash, prevMode string
		var available bool
		key := mode + ":" + replace
		err := tx.QueryRowContext(ctx, `SELECT id,job_id,sha256,mode,EXISTS(SELECT 1 FROM transcript_segments WHERE import_id=i.id)
            FROM transcript_imports i WHERE lecture_id=? AND (request_id=? OR (sha256=? AND ?='append' AND EXISTS(SELECT 1 FROM transcript_segments WHERE import_id=i.id)))
            ORDER BY request_id=? DESC LIMIT 1`, lecture, request, hash, mode, request).Scan(&out.ID, &out.JobID, &prevHash, &prevMode, &available)
		if err == nil {
			if !available || hash != prevHash || (key != prevMode && mode != "append") {
				return ErrJobConflict
			}
			out.Duplicate = true
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if replace != "" {
			var job string
			err := tx.QueryRowContext(ctx, `SELECT job_id FROM transcript_imports i WHERE lecture_id=? AND id=?
                AND EXISTS(SELECT 1 FROM transcript_segments WHERE import_id=i.id)
                AND NOT EXISTS(SELECT 1 FROM transcript_segments WHERE import_id=i.id AND (chunk_id IS NOT NULL OR is_user_verified=1))`, lecture, replace).Scan(&job)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrJobConflict
			}
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE jobs SET state='cancelled', generation=generation+1,lease_until_ms=0,updated_at=? WHERE id=? AND state IN ('queued','running','paused')`, nowRFC3339(), job); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `DELETE FROM transcript_segments WHERE lecture_id=? AND import_id=?`, lecture, replace); err != nil {
				return err
			}
		}
		out.ID, err = newUUID()
		if err != nil {
			return err
		}
		for i := range items {
			items[i].ImportID = out.ID
		}
		out.Segments, err = insertTranscriptSegments(ctx, tx, lecture, items)
		if err != nil {
			return err
		}
		j, err := enqueueJob(ctx, tx, JobSpec{Type: SubtitleJob, Target: lecture, Revision: out.ID, Total: len(items)})
		if err != nil {
			return err
		}
		out.JobID = j.ID
		if !translate {
			if _, err = tx.ExecContext(ctx, `UPDATE jobs SET state='done',progress_current=progress_total,result_ref=? WHERE id=?`, out.ID, j.ID); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO transcript_imports(id,lecture_id,request_id,sha256,mode,job_id,created_at) VALUES(?,?,?,?,?,?,?)`, out.ID, lecture, request, hash, key, j.ID, nowRFC3339()); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE lectures SET status='recorded',updated_at=? WHERE id=?`, nowRFC3339(), lecture)
		return err
	})
	if err == nil && out.Duplicate {
		out.Segments, err = r.SubtitleBatch(ctx, out.ID, 0, -1)
	}
	out.Count = len(out.Segments)
	return
}

func (r *Repository) SubtitleBatch(ctx context.Context, id string, offset, n int) ([]TranscriptSegment, error) {
	return r.listTranscriptSegments(ctx, "WHERE import_id=? ORDER BY seq_index LIMIT ? OFFSET ?", id, n, offset)
}
func (r *Repository) CommitSubtitleBatch(ctx context.Context, j Job, batch []TranscriptSegment, zh map[string]string, guard func(func() error) error) (Job, error) {
	step := JobStep{State: "queued", Progress: j.ProgressCurrent + len(batch)}
	if step.Progress == j.ProgressTotal {
		step.State = "done"
		step.ResultRef = j.InputRevision
	}
	return r.CommitJobStep(ctx, j, step, func(tx *sql.Tx) error {
		return guard(func() error {
			for _, seg := range batch {
				text, err := cleanText(zh[seg.ID], 4000, true)
				if err != nil {
					return err
				}
				_, err = tx.ExecContext(ctx, `UPDATE transcript_segments SET zh_translation=? WHERE id=? AND import_id=? AND is_user_verified=0`, text, seg.ID, j.InputRevision)
				if err != nil {
					return err
				}

			}
			return nil
		})
	})
}
