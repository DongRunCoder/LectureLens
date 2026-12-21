package repo

import (
	"context"
	"database/sql"
	"fmt"
)

type Job struct {
	ID              string `json:"id"`
	JobType         string `json:"job_type"`
	TargetID        string `json:"target_id"`
	State           string `json:"state"`
	ProgressCurrent int    `json:"progress_current"`
	ProgressTotal   int    `json:"progress_total"`
	CheckpointJSON  string `json:"checkpoint_json"`
	ErrorCode       string `json:"error_code"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

func (r *Repository) ListBookmarks(ctx context.Context, lectureID string) ([]Bookmark, error) {
	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT id, lecture_id, tag, timestamp_ms, note, resolved, created_at
		FROM bookmarks
		WHERE lecture_id = ?
		ORDER BY timestamp_ms ASC, created_at ASC`, lectureID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Bookmark, 0)
	for rows.Next() {
		var b Bookmark
		var resolved int
		if err := rows.Scan(&b.ID, &b.LectureID, &b.Tag, &b.TimestampMS, &b.Note, &resolved, &b.CreatedAt); err != nil {
			return nil, err
		}
		b.Resolved = resolved != 0
		out = append(out, b)
	}
	return out, rows.Err()
}

func (r *Repository) CreateBookmark(ctx context.Context, lectureID, tag string, timestampMS int64, note string) (Bookmark, error) {
	switch tag {
	case "confused", "important", "ddl", "idea":
	default:
		return Bookmark{}, fmt.Errorf("%w: unsupported bookmark tag", ErrInvalidInput)
	}
	if timestampMS < 0 {
		return Bookmark{}, fmt.Errorf("%w: negative timestamp", ErrInvalidInput)
	}
	cNote, err := cleanText(note, 1000, false)
	if err != nil {
		return Bookmark{}, err
	}
	id, err := newUUID()
	if err != nil {
		return Bookmark{}, err
	}
	now := nowRFC3339()
	bm := Bookmark{ID: id, LectureID: lectureID, Tag: tag, TimestampMS: timestampMS, Note: cNote, CreatedAt: now}
	err = r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM lectures WHERE id = ?`, lectureID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrNotFound
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO bookmarks (id, lecture_id, tag, timestamp_ms, note, resolved, created_at) VALUES (?, ?, ?, ?, ?, 0, ?)`,
			bm.ID, bm.LectureID, bm.Tag, bm.TimestampMS, bm.Note, bm.CreatedAt)
		return err
	})
	return bm, err
}

func (r *Repository) SetBookmarkResolved(ctx context.Context, id string, resolved bool) error {
	val := 0
	if resolved {
		val = 1
	}
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE bookmarks SET resolved = ? WHERE id = ?`, val, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (r *Repository) DeleteBookmark(ctx context.Context, id string) error {
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM bookmarks WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (r *Repository) CreateJob(ctx context.Context, jobType, targetID string, total int) (Job, error) {
	return r.createJob(ctx, jobType, targetID, total, nil)
}

func (r *Repository) CreateLectureRepairJob(ctx context.Context, lectureID, documentID string, total int) (Job, error) {
	return r.createJob(ctx, "ppt_repair", lectureID+":"+documentID, total, func(tx *sql.Tx) error {
		var valid bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM lectures l JOIN documents d ON d.course_id = l.course_id
			WHERE l.id = ? AND d.id = ? AND d.doc_type = 'slides'
			  AND (d.lecture_id IS NULL OR d.lecture_id = l.id)
		)`, lectureID, documentID).Scan(&valid)
		if err == nil && !valid {
			return ErrNotFound
		}
		return err
	})
}

func (r *Repository) createJob(ctx context.Context, jobType, targetID string, total int, validate func(*sql.Tx) error) (Job, error) {
	id, err := newUUID()
	if err != nil {
		return Job{}, err
	}
	now := nowRFC3339()
	job := Job{
		ID: id, JobType: jobType, TargetID: targetID, State: "queued",
		ProgressTotal: total, CheckpointJSON: "{}", CreatedAt: now, UpdatedAt: now,
	}
	err = r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		if validate != nil {
			if err := validate(tx); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO jobs (id, job_type, target_id, state, progress_current, progress_total, checkpoint_json, error_code, created_at, updated_at)
			VALUES (?, ?, ?, ?, 0, ?, '{}', '', ?, ?)`,
			job.ID, job.JobType, job.TargetID, job.State, job.ProgressTotal, job.CreatedAt, job.UpdatedAt)
		return err
	})
	return job, err
}

func (r *Repository) UpdateJob(ctx context.Context, id, state string, current, total int, checkpointJSON, errorCode string) error {
	if checkpointJSON == "" {
		checkpointJSON = "{}"
	}
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE jobs SET state = ?, progress_current = ?, progress_total = ?, checkpoint_json = ?, error_code = ?, updated_at = ?
			WHERE id = ?`, state, current, total, checkpointJSON, errorCode, nowRFC3339(), id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (r *Repository) ListIncompleteJobs(ctx context.Context) ([]Job, error) {
	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT id, job_type, target_id, state, progress_current, progress_total, checkpoint_json, error_code, created_at, updated_at
		FROM jobs
		WHERE state IN ('queued', 'running', 'paused')
		ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Job, 0)
	for rows.Next() {
		var j Job
		if err := rows.Scan(&j.ID, &j.JobType, &j.TargetID, &j.State, &j.ProgressCurrent, &j.ProgressTotal, &j.CheckpointJSON, &j.ErrorCode, &j.CreatedAt, &j.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}
