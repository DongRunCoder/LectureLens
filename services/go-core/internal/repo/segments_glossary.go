package repo

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

func (r *Repository) InsertTranscriptSegments(ctx context.Context, lectureID string, items []TranscriptSegment) ([]TranscriptSegment, error) {
	if len(items) == 0 {
		return []TranscriptSegment{}, nil
	}
	now := nowRFC3339()
	inserted := make([]TranscriptSegment, 0, len(items))
	err := r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM lectures WHERE id = ?`, lectureID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrNotFound
		}
		var nextSeq int
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq_index), -1) + 1 FROM transcript_segments WHERE lecture_id = ?`, lectureID).Scan(&nextSeq); err != nil {
			return err
		}
		var maxEnd int64
		for _, in := range items {
			raw, err := cleanText(in.RawText, 4000, true)
			if err != nil {
				return err
			}
			zh, err := cleanText(in.ZhTranslation, 4000, false)
			if err != nil {
				return err
			}
			id, err := newUUID()
			if err != nil {
				return err
			}
			seg := TranscriptSegment{
				ID:               id,
				LectureID:        lectureID,
				ChunkID:          in.ChunkID,
				SeqIndex:         nextSeq,
				StartMS:          max(0, in.StartMS),
				EndMS:            max(in.StartMS, in.EndMS),
				RawText:          raw,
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
				(id, lecture_id, chunk_id, seq_index, start_ms, end_ms, raw_text, repaired_text, zh_translation, repair_diff_json, repair_confidence, is_user_verified, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, '', ?, '[]', 1.0, 0, ?)`,
				seg.ID, seg.LectureID, chunkArg, seg.SeqIndex, seg.StartMS, seg.EndMS, seg.RawText, seg.ZhTranslation, seg.CreatedAt); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO transcript_fts (segment_id, lecture_id, raw_text, repaired_text, zh_translation)
				VALUES (?, ?, ?, '', ?)`, seg.ID, seg.LectureID, seg.RawText, seg.ZhTranslation); err != nil {
				return err
			}
			inserted = append(inserted, seg)
		}
		if maxEnd > 0 {
			_, err := tx.ExecContext(ctx, `
				UPDATE lectures SET duration_ms = CASE WHEN ? > duration_ms THEN ? ELSE duration_ms END, updated_at = ?
				WHERE id = ?`, maxEnd, maxEnd, now, lectureID)
			if err != nil {
				return err
			}
		}
		return nil
	})
	return inserted, err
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
			if _, err := tx.ExecContext(ctx, `UPDATE transcript_segments SET zh_translation = ? WHERE id = ?`, zh, segID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE transcript_fts SET zh_translation = ? WHERE segment_id = ?`, zh, segID); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *Repository) ListTranscriptSegments(ctx context.Context, lectureID string) ([]TranscriptSegment, error) {
	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT id, lecture_id, COALESCE(chunk_id, ''), seq_index, start_ms, end_ms,
		       raw_text, repaired_text, zh_translation, COALESCE(slide_page_id, ''),
		       repair_diff_json, repair_confidence, is_user_verified, created_at
		FROM transcript_segments
		WHERE lecture_id = ?
		ORDER BY start_ms ASC, seq_index ASC`, lectureID)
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
			&s.RepairDiffJSON, &s.RepairConfidence, &verified, &s.CreatedAt,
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
		       repair_diff_json, repair_confidence, is_user_verified, created_at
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
			&s.RepairDiffJSON, &s.RepairConfidence, &verified, &s.CreatedAt,
		); err != nil {
			return nil, err
		}
		s.IsUserVerified = verified != 0
		out = append(out, s)
	}
	return out, rows.Err()
}

func (r *Repository) ListCourseGlossary(ctx context.Context, courseID string) ([]GlossaryTerm, error) {
	rows, err := r.store.DB().QueryContext(ctx, `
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
			VALUES (?, ?, ?, ?, ?, '', 1)
			ON CONFLICT(course_id, term_en) DO UPDATE SET
				term_zh = CASE WHEN excluded.term_zh != '' THEN excluded.term_zh ELSE glossary_terms.term_zh END,
				explanation = CASE WHEN excluded.explanation != '' THEN excluded.explanation ELSE glossary_terms.explanation END,
				frequency = glossary_terms.frequency + 1`,
			term.ID, term.CourseID, term.TermEn, term.TermZh, term.Explanation)
		if err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT id, frequency FROM glossary_terms WHERE course_id = ? AND term_en = ?`,
			courseID, strings.TrimSpace(term.TermEn)).Scan(&term.ID, &term.Frequency)
	})
	if err != nil {
		return GlossaryTerm{}, fmt.Errorf("upsert glossary term: %w", err)
	}
	return term, nil
}
