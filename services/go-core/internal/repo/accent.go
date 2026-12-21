package repo

import (
	"context"
	"crypto/rand"
	"database/sql"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"regexp"
	"strings"
)

var accentWords = regexp.MustCompile(`[\p{L}\p{N}]+(?:['-][\p{L}\p{N}]+)*`)

// Strip common context and learn only compact substitutions, never a complete rewrite.
func learnAccent(ctx context.Context, tx *sql.Tx, segmentID string) error {
	var course, raw, fixed string
	var verified bool
	if err := tx.QueryRowContext(ctx, `SELECT l.course_id,s.raw_text,s.repaired_text,s.is_user_verified
 FROM transcript_segments s JOIN lectures l ON l.id=s.lecture_id WHERE s.id=?`, segmentID).Scan(&course, &raw, &fixed, &verified); err != nil || !verified {
		return err
	}
	if secrets.LooksLikeSecret(raw) || secrets.LooksLikeSecret(fixed) {
		return nil
	}
	a, b := accentWords.FindAllString(raw, -1), accentWords.FindAllString(fixed, -1)
	for len(a) > 0 && len(b) > 0 && strings.EqualFold(a[0], b[0]) {
		a = a[1:]
		b = b[1:]
	}
	for len(a) > 0 && len(b) > 0 && strings.EqualFold(a[len(a)-1], b[len(b)-1]) {
		a = a[:len(a)-1]
		b = b[:len(b)-1]
	}
	if len(a) == 0 || len(b) == 0 || len(a) > 6 || len(b) > 5 {
		return nil
	}
	from, to := strings.Join(a, " "), strings.Join(b, " ")
	if len([]rune(from)) < 2 || len(from) > 96 || len(to) > 96 {
		return nil
	}
	excerpt := []rune(raw)
	_, err := tx.ExecContext(ctx, `INSERT INTO accent_corrections(id,course_id,original,correction,context,updated_at)
 VALUES(?,?,?,?,?,?) ON CONFLICT(course_id,original,correction) DO NOTHING`, rand.Text(), course, from, to, string(excerpt[:min(180, len(excerpt))]), nowRFC3339())
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO accent_examples(segment_id,correction_id)
 SELECT ?,id FROM accent_corrections WHERE course_id=? AND original=? AND correction=?`, segmentID, course, from, to)
	return err
}

func (r *Repository) ASRGlossary(ctx context.Context, course string) ([]GlossaryTerm, error) {
	terms, err := r.ListCourseGlossary(ctx, course)
	if err != nil {
		return nil, err
	}
	rows, err := r.store.DB().QueryContext(ctx, `SELECT id,original,correction,frequency FROM accent_corrections
 WHERE course_id=? AND status IN ('active','confirmed') AND frequency>0 ORDER BY frequency DESC,id`, course)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var learned []GlossaryTerm
	for rows.Next() {
		var t GlossaryTerm
		t.CourseID = course
		if err := rows.Scan(&t.ID, &t.PhoneticHint, &t.TermEn, &t.Frequency); err != nil {
			return nil, err
		}
		t.ID = "accent:" + t.ID
		learned = append(learned, t)
	}
	return append(learned, terms...), rows.Err()
}
