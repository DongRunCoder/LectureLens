package repo

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"strings"
)

func (r *Repository) InsertTranscriptSegments(ctx context.Context, lectureID string, items []TranscriptSegment) ([]TranscriptSegment, error) {
	if len(items) == 0 {
		return []TranscriptSegment{}, nil
	}
	var inserted []TranscriptSegment
	err := r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM lectures WHERE id = ?`, lectureID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrNotFound
		}
		var err error
		inserted, err = insertTranscriptSegments(ctx, tx, lectureID, items)
		return err
	})
	return inserted, err
}

func (r *Repository) CompleteAudioChunk(ctx context.Context, chunk AudioChunk, items []TranscriptSegment) ([]TranscriptSegment, error) {
	return r.CompleteAudioChunkGuarded(ctx, chunk, items, nil)
}

func (r *Repository) CompleteAudioChunkGuarded(ctx context.Context, chunk AudioChunk, items []TranscriptSegment, guard func(func() error) error) ([]TranscriptSegment, error) {
	inserted := []TranscriptSegment{}
	err := r.store.WriteDurableTxGuarded(ctx, func(tx *sql.Tx) error {
		var status, sha256 string
		var startMS, endMS int64
		var existing int
		if err := tx.QueryRowContext(ctx, `
			SELECT asr_status, sha256, start_ms, end_ms, (SELECT COUNT(*) FROM transcript_segments WHERE chunk_id = audio_chunks.id)
			FROM audio_chunks WHERE id = ? AND lecture_id = ?`, chunk.ID, chunk.LectureID).Scan(&status, &sha256, &startMS, &endMS, &existing); err != nil {
			return err
		}
		if status == "done" {
			return nil
		}
		if chunk.SHA256 != sha256 || chunk.StartMS != startMS || chunk.EndMS != endMS {
			return ErrAudioChunkConflict
		}
		if existing == 0 && len(items) > 0 {
			var err error
			inserted, err = insertTranscriptSegments(ctx, tx, chunk.LectureID, items)
			if err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `
			UPDATE audio_chunks
			SET asr_status = 'done', asr_attempts = 0, asr_retry_at_ms = 0, translation_pending = (translation_pending != 0 AND EXISTS (
 SELECT 1 FROM transcript_segments WHERE chunk_id = ? AND zh_translation = ''
 ))
 WHERE id = ?`, chunk.ID, chunk.ID)
		return err
	}, guard)
	if err != nil {
		return nil, err
	}
	return inserted, err
}

func insertTranscriptSegments(ctx context.Context, tx *sql.Tx, lectureID string, items []TranscriptSegment) ([]TranscriptSegment, error) {
	now := nowRFC3339()
	inserted := make([]TranscriptSegment, 0, len(items))
	var nextSeq int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq_index), -1) + 1 FROM transcript_segments WHERE lecture_id = ?`, lectureID).Scan(&nextSeq); err != nil {
		return nil, err
	}
	var maxEnd int64
	for _, in := range items {
		raw, err := cleanText(in.RawText, 4000, true)
		if err != nil {
			return nil, err
		}
		zh, err := cleanText(in.ZhTranslation, 4000, false)
		if err != nil {
			return nil, err
		}
		fixed, err := cleanText(in.RepairedText, 4000, false)
		if err != nil {
			return nil, err
		}
		id := in.ID
		if id == "" {
			id, err = newUUID()
			if err != nil {
				return nil, err
			}
		}
		seg := TranscriptSegment{
			ImportID:         in.ImportID,
			ID:               id,
			LectureID:        lectureID,
			ChunkID:          in.ChunkID,
			SeqIndex:         nextSeq,
			StartMS:          max(0, in.StartMS),
			EndMS:            max(in.StartMS, in.EndMS),
			RawText:          raw,
			RepairedText:     fixed,
			ZhTranslation:    zh,
			RepairConfidence: 1.0,
			CreatedAt:        now,
		}
		nextSeq++
		if seg.EndMS > maxEnd {
			maxEnd = seg.EndMS
		}
		var chunkArg any
		if seg.ChunkID != "" {
			chunkArg = seg.ChunkID
		}
		if _, err := tx.ExecContext(ctx, `
				INSERT INTO transcript_segments
				(id, lecture_id, chunk_id, seq_index, start_ms, end_ms, raw_text, repaired_text, zh_translation, repair_diff_json, repair_confidence, is_user_verified, created_at,import_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, '[]', 1.0, 0, ?,?)`,
			seg.ID, seg.LectureID, chunkArg, seg.SeqIndex, seg.StartMS, seg.EndMS, seg.RawText, seg.RepairedText, seg.ZhTranslation, seg.CreatedAt, seg.ImportID); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `
				INSERT INTO transcript_fts (segment_id, lecture_id, raw_text, repaired_text, zh_translation)
			VALUES (?, ?, ?, ?, ?)`, seg.ID, seg.LectureID, seg.RawText, seg.RepairedText, seg.ZhTranslation); err != nil {
			return nil, err
		}
		inserted = append(inserted, seg)
	}
	if maxEnd > 0 {
		_, err := tx.ExecContext(ctx, `
				UPDATE lectures SET duration_ms = CASE WHEN ? > duration_ms THEN ? ELSE duration_ms END, updated_at = ?
				WHERE id = ?`, maxEnd, maxEnd, now, lectureID)
		if err != nil {
			return nil, err
		}
	}
	return inserted, nil
}

func (r *Repository) UpdateSegmentTranslations(ctx context.Context, updates map[string]string) error {
	if len(updates) == 0 {
		return nil
	}
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		for segID, zhRaw := range updates {
			zh, err := cleanText(zhRaw, 4000, false)
			if err != nil {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE transcript_segments SET zh_translation = ? WHERE id = ? AND is_user_verified=0`, zh, segID); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *Repository) ListTranscriptSegments(ctx context.Context, lectureID string) ([]TranscriptSegment, error) {
	return r.listTranscriptSegments(ctx, `WHERE lecture_id = ? ORDER BY start_ms, seq_index`, lectureID)
}

// ListEvidenceSegments keeps unapproved low-confidence candidates in the review workspace.
func (r *Repository) ListEvidenceSegments(ctx context.Context, lectureID string) ([]TranscriptSegment, error) {
	segments, err := r.ListTranscriptSegments(ctx, lectureID)
	filterEvidenceRepairs(segments)
	return segments, err
}

// ListEvidenceClip returns at most 12 evidence segments in playback order.
func (r *Repository) ListEvidenceClip(ctx context.Context, lectureID string, centerMS int64) ([]TranscriptSegment, error) {
	const limit, windowMS = 12, 90_000
	var segments []TranscriptSegment
	var err error
	if centerMS == 0 {
		segments, err = r.listTranscriptSegments(ctx, `WHERE lecture_id = ? ORDER BY start_ms, seq_index LIMIT ?`, lectureID, limit)
	} else {
		upper := min(math.MaxInt64-windowMS, centerMS) + windowMS
		lower := max(0, centerMS-windowMS)
		segments, err = r.listTranscriptSegments(ctx, `
			WHERE lecture_id = ? AND start_ms <= ? AND end_ms >= ?
			ORDER BY CASE
				WHEN start_ms > ? THEN start_ms - ?
				WHEN end_ms < ? THEN ? - end_ms
				ELSE 0
			END, start_ms, seq_index LIMIT ?`, lectureID, upper, lower, centerMS, centerMS, centerMS, centerMS, limit)
		sort.SliceStable(segments, func(i, j int) bool {
			if segments[i].StartMS != segments[j].StartMS {
				return segments[i].StartMS < segments[j].StartMS
			}
			return segments[i].SeqIndex < segments[j].SeqIndex
		})
	}
	filterEvidenceRepairs(segments)
	return segments, err
}

func filterEvidenceRepairs(segments []TranscriptSegment) {
	for i := range segments {
		seg := &segments[i]
		if seg.RepairedText == "" || (!seg.IsUserVerified && seg.RepairConfidence < MinSafeRepairConfidence) {
			seg.RepairedText = ""
			seg.RepairDiffJSON = ""
		} else if seg.RepairZhTranslation != "" {
			seg.ZhTranslation = seg.RepairZhTranslation
		}
		seg.RepairZhTranslation = ""
	}
}

func (r *Repository) ListChunkTranscriptSegments(ctx context.Context, chunkID string) ([]TranscriptSegment, error) {
	return r.listTranscriptSegments(ctx, `WHERE chunk_id = ? ORDER BY start_ms, seq_index`, chunkID)
}

func (r *Repository) ListSegmentsBefore(ctx context.Context, lectureID string, beforeMS int64, limit int) ([]TranscriptSegment, error) {
	segments, err := r.listTranscriptSegments(ctx, `WHERE lecture_id = ? AND start_ms < ? ORDER BY start_ms DESC, seq_index DESC LIMIT ?`, lectureID, beforeMS, limit)
	for i, j := 0, len(segments)-1; i < j; i, j = i+1, j-1 {
		segments[i], segments[j] = segments[j], segments[i]
	}
	return segments, err
}

func (r *Repository) listTranscriptSegments(ctx context.Context, clause string, values ...any) ([]TranscriptSegment, error) {
	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT id, lecture_id, COALESCE(chunk_id, ''), seq_index, start_ms, end_ms,
		       raw_text, repaired_text, zh_translation, COALESCE(slide_page_id, ''),
		       repair_diff_json, repair_confidence, is_user_verified, repair_revision, repair_zh_translation, created_at,import_id,off_slide
		FROM transcript_segments `+clause, values...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TranscriptSegment, 0)
	for rows.Next() {
		var s TranscriptSegment
		var verified int
		if err := rows.Scan(
			&s.ID, &s.LectureID, &s.ChunkID, &s.SeqIndex, &s.StartMS, &s.EndMS,
			&s.RawText, &s.RepairedText, &s.ZhTranslation, &s.SlidePageID,
			&s.RepairDiffJSON, &s.RepairConfidence, &verified, &s.RepairRevision, &s.RepairZhTranslation, &s.CreatedAt, &s.ImportID, &s.OffSlide,
		); err != nil {
			return nil, err
		}
		s.IsUserVerified = verified != 0
		out = append(out, s)
	}
	return out, rows.Err()
}

func (r *Repository) ListRecentSegments(ctx context.Context, lectureID string, limit int) ([]TranscriptSegment, error) {
	if limit <= 0 {
		limit = 3
	}
	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT id, lecture_id, COALESCE(chunk_id, ''), seq_index, start_ms, end_ms,
		       raw_text, repaired_text, zh_translation, COALESCE(slide_page_id, ''),
		       repair_diff_json, repair_confidence, is_user_verified, repair_revision, repair_zh_translation, created_at,import_id,off_slide
		FROM (
			SELECT * FROM transcript_segments WHERE lecture_id = ? ORDER BY seq_index DESC LIMIT ?
		) ORDER BY seq_index ASC`, lectureID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TranscriptSegment, 0)
	for rows.Next() {
		var s TranscriptSegment
		var verified int
		if err := rows.Scan(
			&s.ID, &s.LectureID, &s.ChunkID, &s.SeqIndex, &s.StartMS, &s.EndMS,
			&s.RawText, &s.RepairedText, &s.ZhTranslation, &s.SlidePageID,
			&s.RepairDiffJSON, &s.RepairConfidence, &verified, &s.RepairRevision, &s.RepairZhTranslation, &s.CreatedAt, &s.ImportID, &s.OffSlide,
		); err != nil {
			return nil, err
		}
		s.IsUserVerified = verified != 0
		out = append(out, s)
	}
	return out, rows.Err()
}

func (r *Repository) ListCourseGlossary(ctx context.Context, courseID string) ([]GlossaryTerm, error) {
	return listCourseGlossary(ctx, r.store.DB(), courseID)
}

func listCourseGlossary(ctx context.Context, reader rowsQueryer, courseID string) ([]GlossaryTerm, error) {
	rows, err := reader.QueryContext(ctx, `
		SELECT id, course_id, term_en, term_zh, explanation, phonetic_hint, frequency
		FROM glossary_terms WHERE course_id = ?
		ORDER BY term_en ASC`, courseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]GlossaryTerm, 0)
	for rows.Next() {
		var t GlossaryTerm
		if err := rows.Scan(&t.ID, &t.CourseID, &t.TermEn, &t.TermZh, &t.Explanation, &t.PhoneticHint, &t.Frequency); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (r *Repository) UpsertGlossaryTerm(ctx context.Context, courseID, termEn, termZh, explanation string) (GlossaryTerm, error) {
	return r.UpsertGlossaryTermWithHint(ctx, courseID, termEn, termZh, explanation, nil)
}

func (r *Repository) UpsertGlossaryTermWithHint(ctx context.Context, courseID, termEn, termZh, explanation string, aliases *string) (GlossaryTerm, error) {
	en, err := cleanText(termEn, 80, true)
	if err != nil {
		return GlossaryTerm{}, err
	}
	zh, err := cleanText(termZh, 80, false)
	if err != nil {
		return GlossaryTerm{}, err
	}
	exp, err := cleanText(explanation, 300, false)
	if err != nil {
		return GlossaryTerm{}, err
	}
	id, err := newUUID()
	if err != nil {
		return GlossaryTerm{}, err
	}
	term := GlossaryTerm{ID: id, CourseID: courseID, TermEn: en, TermZh: zh, Explanation: exp, Frequency: 1}
	if aliases != nil {
		term.PhoneticHint, err = cleanText(*aliases, 200, false)
		if err != nil {
			return GlossaryTerm{}, err
		}
	}
	err = r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM courses WHERE id = ?`, courseID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrNotFound
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO glossary_terms (id, course_id, term_en, term_zh, explanation, phonetic_hint, frequency)
			VALUES (?, ?, ?, ?, ?, ?, 1)
			ON CONFLICT(course_id, term_en) DO UPDATE SET
				term_zh = CASE WHEN excluded.term_zh != '' THEN excluded.term_zh ELSE glossary_terms.term_zh END,
				explanation = CASE WHEN excluded.explanation != '' THEN excluded.explanation ELSE glossary_terms.explanation END,
				phonetic_hint = CASE WHEN ? THEN excluded.phonetic_hint ELSE glossary_terms.phonetic_hint END,
				frequency = glossary_terms.frequency + 1`,
			term.ID, term.CourseID, term.TermEn, term.TermZh, term.Explanation, term.PhoneticHint, aliases != nil)
		if err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT id, term_zh, explanation, phonetic_hint, frequency FROM glossary_terms WHERE course_id = ? AND term_en = ?`,
			courseID, strings.TrimSpace(term.TermEn)).Scan(&term.ID, &term.TermZh, &term.Explanation, &term.PhoneticHint, &term.Frequency)
	})
	if err != nil {
		return GlossaryTerm{}, fmt.Errorf("upsert glossary term: %w", err)
	}
	return term, nil
}
