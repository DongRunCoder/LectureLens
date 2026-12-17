package repo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

type AudioChunk struct {
	ID        string `json:"id"`
	LectureID string `json:"lecture_id"`
	SeqIndex  int    `json:"seq_index"`
	StartMS   int64  `json:"start_ms"`
	EndMS     int64  `json:"end_ms"`
	FilePath  string `json:"file_path"`
	ASRStatus string `json:"asr_status"`
	SHA256    string `json:"sha256"`
	CreatedAt string `json:"created_at"`
}

type TranscriptSegment struct {
	ID               string  `json:"id"`
	LectureID        string  `json:"lecture_id"`
	ChunkID          string  `json:"chunk_id,omitempty"`
	SeqIndex         int     `json:"seq_index"`
	StartMS          int64   `json:"start_ms"`
	EndMS            int64   `json:"end_ms"`
	RawText          string  `json:"raw_text"`
	RepairedText     string  `json:"repaired_text,omitempty"`
	ZhTranslation    string  `json:"zh_translation"`
	SlidePageID      string  `json:"slide_page_id,omitempty"`
	RepairDiffJSON   string  `json:"repair_diff_json,omitempty"`
	RepairConfidence float64 `json:"repair_confidence"`
	IsUserVerified   bool    `json:"is_user_verified"`
	CreatedAt        string  `json:"created_at"`
}

type GlossaryTerm struct {
	ID           string `json:"id"`
	CourseID     string `json:"course_id"`
	TermEn       string `json:"term_en"`
	TermZh       string `json:"term_zh"`
	Explanation  string `json:"explanation"`
	PhoneticHint string `json:"phonetic_hint"`
	Frequency    int    `json:"frequency"`
}

func (r *Repository) GetLecture(ctx context.Context, lectureID string) (Lecture, error) {
	var l Lecture
	var autoDel int
	err := r.store.DB().QueryRowContext(ctx, `
		SELECT l.id, l.course_id, l.title, l.source_type, l.status, l.duration_ms, l.audio_auto_delete,
		       COUNT(b.id) AS bookmark_count,
		       COALESCE(SUM(CASE WHEN b.tag = 'confused' AND b.resolved = 0 THEN 1 ELSE 0 END), 0) AS confused_count,
		       l.created_at, l.updated_at
		FROM lectures l
		LEFT JOIN bookmarks b ON b.lecture_id = l.id
		WHERE l.id = ?
		GROUP BY l.id`, lectureID).Scan(
		&l.ID, &l.CourseID, &l.Title, &l.SourceType, &l.Status, &l.DurationMS, &autoDel,
		&l.BookmarkCount, &l.ConfusedCount, &l.CreatedAt, &l.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Lecture{}, ErrNotFound
	}
	if err != nil {
		return Lecture{}, err
	}
	l.AudioAutoDelete = autoDel != 0
	return l, nil
}

func (r *Repository) UpdateLectureState(ctx context.Context, lectureID, status string, durationMS int64) error {
	now := nowRFC3339()
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE lectures
			SET status = CASE WHEN ? != '' THEN ? ELSE status END,
			    duration_ms = CASE WHEN ? > duration_ms THEN ? ELSE duration_ms END,
			    updated_at = ?
			WHERE id = ?`, status, status, durationMS, durationMS, now, lectureID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (r *Repository) RecoverInterruptedLectures(ctx context.Context) (int64, error) {
	now := nowRFC3339()
	var recovered int64
	err := r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE lectures SET status = 'recovered', updated_at = ? WHERE status = 'recording'`, now)
		if err != nil {
			return err
		}
		recovered, _ = res.RowsAffected()
		return nil
	})
	return recovered, err
}

func (r *Repository) UpsertAudioChunk(ctx context.Context, c AudioChunk) (AudioChunk, error) {
	if c.SeqIndex < 0 || c.StartMS < 0 || c.EndMS < c.StartMS || strings.TrimSpace(c.FilePath) == "" {
		return AudioChunk{}, fmt.Errorf("%w: invalid audio chunk metadata", ErrInvalidInput)
	}
	if c.ID == "" {
		id, err := newUUID()
		if err != nil {
			return AudioChunk{}, err
		}
		c.ID = id
	}
	if c.ASRStatus == "" {
		c.ASRStatus = "saved"
	}
	if c.CreatedAt == "" {
		c.CreatedAt = nowRFC3339()
	}
	err := r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM lectures WHERE id = ?`, c.LectureID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrNotFound
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO audio_chunks (id, lecture_id, seq_index, start_ms, end_ms, file_path, asr_status, sha256, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(lecture_id, seq_index) DO UPDATE SET
				start_ms = excluded.start_ms,
				end_ms = excluded.end_ms,
				file_path = excluded.file_path,
				asr_status = excluded.asr_status,
				sha256 = excluded.sha256`,
			c.ID, c.LectureID, c.SeqIndex, c.StartMS, c.EndMS, c.FilePath, c.ASRStatus, c.SHA256, c.CreatedAt)
		if err != nil {
			return err
		}
		var actualID string
		if err := tx.QueryRowContext(ctx, `SELECT id FROM audio_chunks WHERE lecture_id = ? AND seq_index = ?`, c.LectureID, c.SeqIndex).Scan(&actualID); err == nil {
			c.ID = actualID
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE lectures SET duration_ms = CASE WHEN ? > duration_ms THEN ? ELSE duration_ms END, updated_at = ?
			WHERE id = ?`, c.EndMS, c.EndMS, nowRFC3339(), c.LectureID)
		return err
	})
	return c, err
}

func (r *Repository) UpdateAudioChunkStatus(ctx context.Context, chunkID, asrStatus string) error {
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE audio_chunks SET asr_status = ? WHERE id = ?`, asrStatus, chunkID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (r *Repository) ListAudioChunks(ctx context.Context, lectureID string) ([]AudioChunk, error) {
	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT id, lecture_id, seq_index, start_ms, end_ms, file_path, asr_status, sha256, created_at
		FROM audio_chunks WHERE lecture_id = ? ORDER BY seq_index ASC`, lectureID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AudioChunk, 0)
	for rows.Next() {
		var c AudioChunk
		if err := rows.Scan(&c.ID, &c.LectureID, &c.SeqIndex, &c.StartMS, &c.EndMS, &c.FilePath, &c.ASRStatus, &c.SHA256, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *Repository) GetAudioChunk(ctx context.Context, lectureID, chunkID string) (AudioChunk, error) {
	var c AudioChunk
	err := r.store.DB().QueryRowContext(ctx, `
		SELECT id, lecture_id, seq_index, start_ms, end_ms, file_path, asr_status, sha256, created_at
		FROM audio_chunks WHERE lecture_id = ? AND id = ?`, lectureID, chunkID).Scan(
		&c.ID, &c.LectureID, &c.SeqIndex, &c.StartMS, &c.EndMS, &c.FilePath, &c.ASRStatus, &c.SHA256, &c.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return AudioChunk{}, ErrNotFound
	}
	return c, err
}
