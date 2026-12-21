package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const DocumentProcessingJob = "document_ocr"

const documentOCRNeeded = "needs_vision = 1 AND TRIM(enhanced_markdown) = ''"

func readDocumentProgress(ctx context.Context, tx *sql.Tx, documentID string) (current, total int, err error) {
	err = tx.QueryRowContext(ctx, "SELECT COUNT(*) - COUNT(CASE WHEN "+documentOCRNeeded+" THEN 1 END), COUNT(*) FROM document_pages WHERE document_id = ?", documentID).Scan(&current, &total)
	return
}

// The job and its source reference are written together so a restarted Core
// can recover parsing even if the first Worker call never happened.
func queueDocumentProcessing(ctx context.Context, tx *sql.Tx, doc Document) error {
	current, total, err := readDocumentProgress(ctx, tx, doc.ID)
	if err != nil {
		return err
	}
	if total > 0 && current == total && total >= doc.PageCount {
		if doc.ParseStatus == "ready" || doc.ParseStatus == "partial" {
			return nil
		}
	}
	id, err := newUUID()
	if err != nil {
		return err
	}
	now := nowRFC3339()
	_, err = tx.ExecContext(ctx, `INSERT INTO jobs
		(id, job_type, target_id, state, progress_current, progress_total, checkpoint_json, error_code, created_at, updated_at)
		VALUES (?, 'document_ocr', ?, 'queued', ?, ?, '{}', '', ?, ?)
		ON CONFLICT(target_id) WHERE job_type = 'document_ocr' DO UPDATE SET
			state = 'queued', progress_current = excluded.progress_current, progress_total = excluded.progress_total,
			checkpoint_json = '{}', error_code = '', updated_at = excluded.updated_at
		WHERE jobs.state IN ('paused', 'failed', 'done')`, id, doc.ID, current, total, now, now)
	if err == nil {
		state := "pending"
		if total > 0 && total >= doc.PageCount && (doc.ParseStatus == "partial" || doc.ParseStatus == "ready") {
			state = "partial"
		}
		_, err = tx.ExecContext(ctx, "UPDATE documents SET parse_status = ? WHERE id = ?", state, doc.ID)
	}
	return err
}

func (r *Repository) QueueDocumentProcessing(ctx context.Context, documentID string) error {
	return r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		doc := Document{ID: documentID}
		if err := tx.QueryRowContext(ctx, "SELECT file_path, parse_status, page_count FROM documents WHERE id = ?", documentID).Scan(&doc.FilePath, &doc.ParseStatus, &doc.PageCount); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if doc.FilePath == "" || strings.Contains(doc.FilePath, "://") {
			return fmt.Errorf("%w: 仅可重试本地导入的课件", ErrInvalidInput)
		}
		return queueDocumentProcessing(ctx, tx, doc)
	})
}

func (r *Repository) RunnableDocumentProcessingJobs(ctx context.Context) ([]Job, error) {
	rows, err := r.store.DB().QueryContext(ctx, `SELECT id, job_type, target_id, state, progress_current,
		progress_total, checkpoint_json, error_code, created_at, updated_at FROM jobs
		WHERE job_type = 'document_ocr' AND state IN ('queued', 'running')
		ORDER BY updated_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []Job
	for rows.Next() {
		var job Job
		if err := rows.Scan(&job.ID, &job.JobType, &job.TargetID, &job.State, &job.ProgressCurrent, &job.ProgressTotal,
			&job.CheckpointJSON, &job.ErrorCode, &job.CreatedAt, &job.UpdatedAt); err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func (r *Repository) ResumeDocumentOCRWithCredentials(ctx context.Context) error {
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE jobs SET state = 'queued', checkpoint_json = '{}', error_code = '', updated_at = ?
			WHERE job_type = 'document_ocr' AND state = 'paused' AND error_code = 'ocr_unavailable'`, nowRFC3339())
		return err
	})
}

func requireDocumentJob(ctx context.Context, tx *sql.Tx, job Job) error {
	var state, checkpoint string
	err := tx.QueryRowContext(ctx, `SELECT j.state, j.checkpoint_json FROM jobs j JOIN documents d ON d.id = j.target_id
		WHERE j.id = ? AND j.target_id = ? AND j.job_type = 'document_ocr'`, job.ID, job.TargetID).Scan(&state, &checkpoint)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err == nil && ((state != "running" && state != "queued") || checkpoint != job.CheckpointJSON) {
		return ErrResultInputsChanged
	}
	return err
}

func persistDocumentJobProgress(ctx context.Context, tx *sql.Tx, job Job, state, errorCode, checkpoint string) error {
	current, total, err := readDocumentProgress(ctx, tx, job.TargetID)
	if err != nil {
		return err
	}
	var expected int
	if err := tx.QueryRowContext(ctx, "SELECT page_count FROM documents WHERE id = ?", job.TargetID).Scan(&expected); err != nil {
		return err
	}
	expected = max(total, expected)
	status := "partial"
	if total == 0 || total < expected {
		status = "pending"
		if state == "failed" {
			status = "failed"
		}
	} else if current == total {
		status, state, errorCode = "ready", "done", ""
	} else if state == "done" {
		state, errorCode = "paused", "ocr_incomplete"
	}
	now := nowRFC3339()
	if _, err := tx.ExecContext(ctx, "UPDATE documents SET parse_status = ?, page_count = ? WHERE id = ?", status, expected, job.TargetID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE jobs SET state = ?, progress_current = ?, progress_total = ?,
		checkpoint_json = ?, error_code = ?, updated_at = ? WHERE id = ?`, state, current, expected, checkpoint, errorCode, now, job.ID)
	return err
}

func (r *Repository) NextDocumentBasePage(ctx context.Context, documentID string) (int, error) {
	var next int
	err := r.store.DB().QueryRowContext(ctx, "SELECT COALESCE(MIN(n), 1) FROM (SELECT 1 AS n WHERE NOT EXISTS (SELECT 1 FROM document_pages WHERE document_id = ?1 AND page_no = 1) UNION ALL SELECT page_no + 1 FROM document_pages p WHERE document_id = ?1 AND NOT EXISTS (SELECT 1 FROM document_pages next WHERE next.document_id = p.document_id AND next.page_no = p.page_no + 1))", documentID).Scan(&next)
	return next, err
}

func (r *Repository) SaveDocumentBase(ctx context.Context, job Job, pages []DocumentPage, expected int, guard func(func() error) error) error {
	return r.store.WriteDurableTxGuarded(ctx, func(tx *sql.Tx) error {
		if err := requireDocumentJob(ctx, tx, job); err != nil {
			return err
		}
		var parseStatus string
		var total int
		if err := tx.QueryRowContext(ctx, "SELECT parse_status, page_count FROM documents WHERE id = ?", job.TargetID).Scan(&parseStatus, &total); err != nil {
			return err
		}
		if parseStatus != "pending" || (total != 0 && total != expected) {
			return ErrResultInputsChanged
		}
		if _, err := insertDocumentPages(ctx, tx, job.TargetID, pages); err != nil {
			return err
		}
		if total == 0 {
			if _, err := tx.ExecContext(ctx, "UPDATE documents SET page_count = ? WHERE id = ?", expected, job.TargetID); err != nil {
				return err
			}
		}
		return persistDocumentJobProgress(ctx, tx, job, "running", "", "{}")
	}, guard)
}

func (r *Repository) NextDocumentOCRPage(ctx context.Context, documentID string, after int) (DocumentPage, bool, error) {
	var page DocumentPage
	var keywords string
	err := r.store.DB().QueryRowContext(ctx, `SELECT id, document_id, page_no, keywords_json
		FROM document_pages WHERE document_id = ? AND page_no > ? AND `+documentOCRNeeded+
		" ORDER BY page_no LIMIT 1", documentID, after).Scan(&page.ID, &page.DocumentID, &page.PageNo, &keywords)
	if errors.Is(err, sql.ErrNoRows) {
		return DocumentPage{}, false, nil
	}
	page.NeedsVision = true
	_ = json.Unmarshal([]byte(keywords), &page.Keywords)
	return page, err == nil, err
}

func (r *Repository) SaveDocumentOCRPage(ctx context.Context, job Job, page DocumentPage, checkpoint string, guard func(func() error) error) error {
	return r.store.WriteDurableTxGuarded(ctx, func(tx *sql.Tx) error {
		if err := requireDocumentJob(ctx, tx, job); err != nil {
			return err
		}
		if page.Keywords == nil {
			page.Keywords = []string{}
		}
		keywords, _ := json.Marshal(page.Keywords)
		res, err := tx.ExecContext(ctx, `UPDATE document_pages SET enhanced_markdown = ?, vision_status = ?, keywords_json = ?
			WHERE id = ? AND document_id = ? AND page_no = ? AND `+documentOCRNeeded,
			page.EnhancedMarkdown, page.VisionStatus, string(keywords), page.ID, job.TargetID, page.PageNo)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			if err != nil {
				return err
			}
			return ErrResultInputsChanged
		}
		// The existing document-page UPDATE trigger invalidates only this page's
		// generated vectors. Publish full-text terms in the same transaction.
		if page.EnhancedMarkdown != "" {
			if _, err := tx.ExecContext(ctx, "UPDATE document_pages_fts SET enhanced_markdown = ? WHERE page_id = ?",
				page.EnhancedMarkdown, page.ID); err != nil {
				return err
			}
		}
		return persistDocumentJobProgress(ctx, tx, job, "running", "", checkpoint)
	}, guard)
}

func (r *Repository) FinishDocumentProcessing(ctx context.Context, job Job, state, errorCode string) error {
	return r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		if err := requireDocumentJob(ctx, tx, job); err != nil {
			return err
		}
		return persistDocumentJobProgress(ctx, tx, job, state, errorCode, job.CheckpointJSON)
	})
}
