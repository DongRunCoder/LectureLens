package repo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

type AudioChunk struct {
	CaptureID          string `json:"capture_id,omitempty"`
	AudioLocalOnly     bool   `json:"audio_local_only"`
	ID                 string `json:"id"`
	LectureID          string `json:"lecture_id"`
	SeqIndex           int    `json:"seq_index"`
	StartMS            int64  `json:"start_ms"`
	EndMS              int64  `json:"end_ms"`
	FilePath           string `json:"file_path"`
	ASRStatus          string `json:"asr_status"`
	SHA256             string `json:"sha256"`
	CreatedAt          string `json:"created_at"`
	TranslationPending bool   `json:"-"`
	ASRAttempts        int    `json:"-"`
	ASRRetryAtMS       int64  `json:"asr_retry_at_ms,omitempty"`
}

var ErrAudioChunkConflict = errors.New("audio chunk sequence already contains different data")

const audioChunkColumns = `id, lecture_id, seq_index, start_ms, end_ms, file_path, asr_status, sha256, created_at, translation_pending != 0, asr_attempts, asr_retry_at_ms,capture_id,audio_local_only`

type TranscriptSegment struct {
	OffSlide            bool    `json:"off_slide"`
	ImportID            string  `json:"import_id,omitempty"`
	ID                  string  `json:"id"`
	LectureID           string  `json:"lecture_id"`
	ChunkID             string  `json:"chunk_id,omitempty"`
	SeqIndex            int     `json:"seq_index"`
	StartMS             int64   `json:"start_ms"`
	EndMS               int64   `json:"end_ms"`
	RawText             string  `json:"raw_text"`
	RepairedText        string  `json:"repaired_text,omitempty"`
	ZhTranslation       string  `json:"zh_translation"`
	RepairZhTranslation string  `json:"repair_zh_translation,omitempty"`
	SlidePageID         string  `json:"slide_page_id,omitempty"`
	RepairDiffJSON      string  `json:"repair_diff_json,omitempty"`
	RepairConfidence    float64 `json:"repair_confidence"`
	RepairRevision      int64   `json:"repair_revision"`
	IsUserVerified      bool    `json:"is_user_verified"`
	CreatedAt           string  `json:"created_at"`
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
		// Startup runs under the exclusive workspace lock. Keep paused and
		// cancelled work untouched and invalidate leases from the old Core.
		for _, statement := range []string{
			`UPDATE jobs SET state='queued',generation=generation+1,lease_until_ms=0,retry_at_ms=0 WHERE state='running' AND dedupe_key IS NOT NULL AND job_type IN ('snapshot_ocr','mock_exam','rag_index','subtitle_translation','media_split','lecture_summary')`,
			`UPDATE lecture_captures SET state=CASE WHEN state='paused' THEN 'paused_interrupted' ELSE 'interrupted' END WHERE state IN ('paused','active')`,
			`UPDATE snapshots SET processing_status='queued' WHERE processing_status='running' AND job_id IN(SELECT id FROM jobs WHERE state='queued')`,
			`UPDATE document_page_tasks SET state='queued',lease_token='',lease_until_ms=0 WHERE state='running'`,
		} {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return err
			}
		}
		// No repair goroutine survives a restart. Retain its page checkpoint
		// for a resume and release the course for background indexing.
		_, err = tx.ExecContext(ctx, `UPDATE jobs SET state='paused', error_code='repair_interrupted', updated_at=?
			WHERE job_type='ppt_repair' AND (state='running' OR state='queued' AND dedupe_key IS NULL)`, now)
		return err
	})
	return recovered, err
}

func (r *Repository) UpsertAudioChunk(ctx context.Context, c AudioChunk) (AudioChunk, error) {
	return r.storeAudioChunk(ctx, c, false)
}

func (r *Repository) StoreImportedAudio(ctx context.Context, c AudioChunk) (AudioChunk, error) {
	return r.storeAudioChunk(ctx, c, true)
}

func (r *Repository) storeAudioChunk(ctx context.Context, c AudioChunk, imported bool) (AudioChunk, error) {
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
	err := r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		var status string
		var duration int64
		err := tx.QueryRowContext(ctx, `SELECT status, duration_ms FROM lectures WHERE id = ?`, c.LectureID).Scan(&status, &duration)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if imported {
			if status == "recording" {
				return ErrRecordingActive
			}
			// Use the current row at commit, in case timestamped subtitles arrived while
			// the audio file was being written.
			c.EndMS = duration + (c.EndMS - c.StartMS)
			c.StartMS = duration
			status = "recorded"
		} else if err := bindChunk(ctx, tx, &c); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO audio_chunks (id, lecture_id, seq_index, start_ms, end_ms, file_path, asr_status, sha256, created_at, translation_pending,capture_id,audio_local_only)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?,?,?)
			ON CONFLICT(lecture_id, seq_index) DO NOTHING`,
			c.ID, c.LectureID, c.SeqIndex, c.StartMS, c.EndMS, c.FilePath, c.ASRStatus, c.SHA256, c.CreatedAt, c.TranslationPending, c.CaptureID, c.AudioLocalOnly)
		if err != nil {
			return err
		}
		actual, err := scanAudioChunk(tx.QueryRowContext(ctx, `SELECT `+audioChunkColumns+` FROM audio_chunks WHERE lecture_id = ? AND seq_index = ?`, c.LectureID, c.SeqIndex))
		if err != nil {
			return err
		}
		if actual.SHA256 != c.SHA256 || actual.StartMS != c.StartMS || actual.EndMS != c.EndMS {
			return ErrAudioChunkConflict
		}
		c = actual
		_, err = tx.ExecContext(ctx, `
			UPDATE lectures SET duration_ms = MAX(?, duration_ms), status = ?, updated_at = ?
			WHERE id = ?`, c.EndMS, status, nowRFC3339(), c.LectureID)
		return err
	})
	return c, err
}

func (r *Repository) UpdateAudioChunkStatus(ctx context.Context, chunkID, asrStatus string) error {
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE audio_chunks SET asr_status = ?, asr_attempts = 0, asr_retry_at_ms = 0 WHERE id = ?`, asrStatus, chunkID)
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
	return r.listAudioChunks(ctx, `WHERE lecture_id = ? ORDER BY seq_index ASC`, lectureID)
}

func (r *Repository) ListQueuedAudioChunks(ctx context.Context, nowMS int64, limit int) ([]AudioChunk, error) {
	return r.listAudioChunks(ctx, `WHERE asr_status = 'saved' OR (asr_status = 'pending_offline' AND asr_retry_at_ms > 0 AND asr_retry_at_ms <= ?)
		ORDER BY created_at, lecture_id, seq_index LIMIT ?`, nowMS, limit)
}

// DeferAudioChunk leaves the original and its timeline unchanged. A zero retry
// time parks the chunk until a provider becomes available or the user retries.
func (r *Repository) DeferAudioChunk(ctx context.Context, chunk AudioChunk, attempts int, retryAtMS int64) error {
	return r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE audio_chunks SET asr_status = 'pending_offline', asr_attempts = ?, asr_retry_at_ms = ?
			WHERE id = ? AND sha256 = ? AND start_ms = ? AND end_ms = ? AND asr_status = ? AND asr_attempts = ? AND asr_retry_at_ms = ?`,
			attempts, retryAtMS, chunk.ID, chunk.SHA256, chunk.StartMS, chunk.EndMS, chunk.ASRStatus, chunk.ASRAttempts, chunk.ASRRetryAtMS)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err == nil && n == 0 {
			return ErrAudioChunkConflict
		}
		return err
	})
}

func (r *Repository) ListAudioTranslationQueue(ctx context.Context) ([]AudioChunk, error) {
	return r.listAudioChunks(ctx, `WHERE asr_status = 'done' AND translation_pending = 1 ORDER BY created_at, lecture_id, seq_index`)
}

func (r *Repository) listAudioChunks(ctx context.Context, clause string, args ...any) ([]AudioChunk, error) {
	rows, err := r.store.DB().QueryContext(ctx, `SELECT `+audioChunkColumns+` FROM audio_chunks `+clause, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AudioChunk, 0)
	for rows.Next() {
		c, err := scanAudioChunk(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *Repository) GetAudioChunk(ctx context.Context, lectureID, chunkID string) (AudioChunk, error) {
	return scanAudioChunk(r.store.DB().QueryRowContext(ctx, `SELECT `+audioChunkColumns+` FROM audio_chunks WHERE lecture_id = ? AND id = ?`, lectureID, chunkID))
}

func (r *Repository) GetAudioChunkAtSequence(ctx context.Context, lectureID string, seq int) (AudioChunk, error) {
	return scanAudioChunk(r.store.DB().QueryRowContext(ctx, `SELECT `+audioChunkColumns+` FROM audio_chunks WHERE lecture_id = ? AND seq_index = ?`, lectureID, seq))
}

func (r *Repository) NextAudioChunkIndex(ctx context.Context, lectureID string) (int, error) {
	var next int
	err := r.store.DB().QueryRowContext(ctx, `SELECT COALESCE(MAX(seq_index), -1) + 1 FROM audio_chunks WHERE lecture_id = ?`, lectureID).Scan(&next)
	return next, err
}

func (r *Repository) CountOfflineAudioChunks(ctx context.Context, lectureID string) (int, error) {
	var count int
	err := r.store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM audio_chunks WHERE lecture_id = ? AND asr_status = 'pending_offline'`, lectureID).Scan(&count)
	return count, err
}

// CorrectLegacyAudioBounds fixes only the fixed zero-to-five-second import marker.
// Times linked to that audio file can safely move by its exact offset; independent
// bookmarks, screenshots, and imported subtitle files remain on their own anchors.
func (r *Repository) CorrectLegacyAudioBounds(ctx context.Context, lectureID string, chunks []AudioChunk) error {
	if len(chunks) == 0 {
		return nil
	}
	return r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		if err := ensureNotRecording(ctx, tx, `SELECT EXISTS (SELECT 1 FROM lectures WHERE id = ? AND status = 'recording')`, lectureID); err != nil {
			return err
		}
		var endMS int64
		for _, chunk := range chunks {
			res, err := tx.ExecContext(ctx, `UPDATE audio_chunks SET start_ms = ?, end_ms = ? WHERE id = ? AND lecture_id = ? AND start_ms = 0 AND end_ms = 5000`,
				chunk.StartMS, chunk.EndMS, chunk.ID, lectureID)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				return errors.Join(err, ErrAudioChunkConflict)
			}
			if chunk.StartMS > 0 {
				if _, err := tx.ExecContext(ctx, `UPDATE transcript_segments SET start_ms = start_ms + ?, end_ms = end_ms + ? WHERE lecture_id = ? AND chunk_id = ?`,
					chunk.StartMS, chunk.StartMS, lectureID, chunk.ID); err != nil {
					return err
				}
			}
			endMS = max(endMS, chunk.EndMS)
		}
		_, err := tx.ExecContext(ctx, `UPDATE lectures SET duration_ms = MAX(duration_ms, ?,
			COALESCE((SELECT MAX(end_ms) FROM transcript_segments WHERE lecture_id = ?), 0)) WHERE id = ?`,
			endMS, lectureID, lectureID)
		return err
	})
}

func (r *Repository) QueueOfflineAudioChunks(ctx context.Context) error {
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		// Keep timed retries. A model or credential recovery also wakes exhausted chunks.
		_, err := tx.ExecContext(ctx, `UPDATE audio_chunks SET asr_status = 'saved'
			WHERE asr_status = 'pending_offline' AND asr_retry_at_ms = 0`)
		return err
	})
}

func (r *Repository) RequeueLectureAudio(ctx context.Context, lectureID string) (int, error) {
	var remaining int
	err := r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE audio_chunks SET asr_status = 'saved', asr_attempts = 0, asr_retry_at_ms = 0
			WHERE lecture_id = ? AND asr_status = 'pending_offline'`, lectureID)
		if err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM audio_chunks WHERE lecture_id = ? AND asr_status = 'saved'`, lectureID).Scan(&remaining)
	})
	return remaining, err
}

func (r *Repository) CompleteAudioTranslation(ctx context.Context, chunkID string, translations map[string]string) (map[string]bool, bool, error) {
	return r.CompleteAudioTranslationGuarded(ctx, chunkID, translations, nil)
}

func (r *Repository) CompleteAudioTranslationGuarded(ctx context.Context, chunkID string, translations map[string]string, guard func(func() error) error) (map[string]bool, bool, error) {
	updated := make(map[string]bool)
	var pending bool
	err := r.store.WriteTxGuarded(ctx, func(tx *sql.Tx) error {
		for segID, raw := range translations {
			zh, err := cleanText(raw, 4000, true)
			if err != nil {
				continue
			}
			result, err := tx.ExecContext(ctx, `UPDATE transcript_segments SET zh_translation = ? WHERE id = ? AND chunk_id = ? AND zh_translation = '' AND is_user_verified=0`, zh, segID, chunkID)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n == 0 {
				continue
			}
			updated[segID] = true
		}
		return tx.QueryRowContext(ctx, `
			UPDATE audio_chunks SET translation_pending = EXISTS (
				SELECT 1 FROM transcript_segments WHERE chunk_id = ? AND zh_translation = '' AND is_user_verified=0
			) WHERE id = ? RETURNING translation_pending`, chunkID, chunkID).Scan(&pending)
	}, guard)
	return updated, pending, err
}

func scanAudioChunk(row interface{ Scan(...any) error }) (AudioChunk, error) {
	var c AudioChunk
	err := row.Scan(
		&c.ID, &c.LectureID, &c.SeqIndex, &c.StartMS, &c.EndMS, &c.FilePath, &c.ASRStatus, &c.SHA256, &c.CreatedAt, &c.TranslationPending,
		&c.ASRAttempts, &c.ASRRetryAtMS, &c.CaptureID, &c.AudioLocalOnly,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return AudioChunk{}, ErrNotFound
	}
	return c, err
}
