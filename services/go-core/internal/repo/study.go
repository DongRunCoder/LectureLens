package repo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

type Snapshot struct {
	ID          string `json:"id"`
	LectureID   string `json:"lecture_id"`
	TimestampMS int64  `json:"timestamp_ms"`
	ImagePath   string `json:"image_path"`
	OCRMarkdown string `json:"ocr_markdown"`
	ParseSource string `json:"parse_source"`
	CreatedAt   string `json:"created_at"`
}

type KnowledgeHit struct {
	Kind        string `json:"kind"` // slide | transcript
	Citation    string `json:"citation"`
	Title       string `json:"title"`
	Snippet     string `json:"snippet"`
	PageNo      int    `json:"page_no,omitempty"`
	LectureID   string `json:"lecture_id,omitempty"`
	TimestampMS int64  `json:"timestamp_ms,omitempty"`
}

func (r *Repository) GetCourse(ctx context.Context, courseID string) (Course, error) {
	var c Course
	err := r.store.DB().QueryRowContext(ctx, `
		SELECT id, code, title, term, language_pair, syllabus_summary, skill_id, canvas_course_id, canvas_synced_at, created_at, updated_at
		FROM courses WHERE id = ?`, courseID).Scan(
		&c.ID, &c.Code, &c.Title, &c.Term, &c.LanguagePair, &c.SyllabusSummary, &c.SkillID, &c.CanvasCourseID, &c.CanvasSyncedAt, &c.CreatedAt, &c.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Course{}, ErrNotFound
	}
	if c.SkillID == "" {
		c.SkillID = "general-academic"
	}
	return c, err
}

func (r *Repository) CreateSnapshot(ctx context.Context, s Snapshot) (Snapshot, error) {
	if s.TimestampMS < 0 || strings.TrimSpace(s.ImagePath) == "" {
		return Snapshot{}, fmt.Errorf("%w: invalid snapshot", ErrInvalidInput)
	}
	id, err := newUUID()
	if err != nil {
		return Snapshot{}, err
	}
	s.ID = id
	if s.ParseSource == "" {
		s.ParseSource = "pending"
	}
	s.CreatedAt = nowRFC3339()
	err = r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM lectures WHERE id = ?`, s.LectureID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrNotFound
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO snapshots (id, lecture_id, timestamp_ms, image_path, ocr_markdown, parse_source, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			s.ID, s.LectureID, s.TimestampMS, s.ImagePath, s.OCRMarkdown, s.ParseSource, s.CreatedAt)
		return err
	})
	return s, err
}

func (r *Repository) ListSnapshots(ctx context.Context, lectureID string) ([]Snapshot, error) {
	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT id, lecture_id, timestamp_ms, image_path, ocr_markdown, parse_source, created_at
		FROM snapshots WHERE lecture_id = ? ORDER BY timestamp_ms ASC, created_at ASC`, lectureID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Snapshot, 0)
	for rows.Next() {
		var s Snapshot
		if err := rows.Scan(&s.ID, &s.LectureID, &s.TimestampMS, &s.ImagePath, &s.OCRMarkdown, &s.ParseSource, &s.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (r *Repository) GetSnapshot(ctx context.Context, lectureID, snapID string) (Snapshot, error) {
	var s Snapshot
	err := r.store.DB().QueryRowContext(ctx, `
		SELECT id, lecture_id, timestamp_ms, image_path, ocr_markdown, parse_source, created_at
		FROM snapshots WHERE lecture_id = ? AND id = ?`, lectureID, snapID).Scan(
		&s.ID, &s.LectureID, &s.TimestampMS, &s.ImagePath, &s.OCRMarkdown, &s.ParseSource, &s.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, ErrNotFound
	}
	return s, err
}

var reFTSToken = regexp.MustCompile(`[A-Za-z0-9_]{2,}|[\p{Han}]{1,}`)

func buildSafeFTSQuery(raw string) string {
	tokens := reFTSToken.FindAllString(raw, 10)
	if len(tokens) == 0 {
		return ""
	}
	quoted := make([]string, 0, len(tokens))
	for _, t := range tokens {
		quoted = append(quoted, `"`+strings.ReplaceAll(t, `"`, "")+`"`)
	}
	return strings.Join(quoted, " OR ")
}

func (r *Repository) SearchCourseKnowledge(ctx context.Context, courseID, query string, limit int) ([]KnowledgeHit, error) {
	if limit <= 0 {
		limit = 8
	}
	ftsQ := buildSafeFTSQuery(query)
	if ftsQ == "" {
		return []KnowledgeHit{}, nil
	}
	half := max(2, limit/2)
	hits := make([]KnowledgeHit, 0, limit)

	// 1. Search slides & course documents via document_pages_fts.
	docRows, err := r.store.DB().QueryContext(ctx, `
		SELECT d.title, p.page_no, p.raw_text, p.enhanced_markdown
		FROM document_pages_fts f
		JOIN document_pages p ON p.id = f.page_id
		JOIN documents d ON d.id = p.document_id
		WHERE d.course_id = ? AND document_pages_fts MATCH ?
		ORDER BY bm25(document_pages_fts)
		LIMIT ?`, courseID, ftsQ, half)
	if err == nil {
		defer docRows.Close()
		for docRows.Next() {
			var title, rawTxt, enh string
			var pageNo int
			if docRows.Scan(&title, &pageNo, &rawTxt, &enh) == nil {
				body := strings.TrimSpace(rawTxt + "\n" + enh)
				if len([]rune(body)) > 360 {
					body = string([]rune(body)[:360]) + "…"
				}
				hits = append(hits, KnowledgeHit{
					Kind:     "slide",
					Citation: fmt.Sprintf("[Slide %d · %s]", pageNo, title),
					Title:    title,
					Snippet:  body,
					PageNo:   pageNo,
				})
			}
		}
	}

	// 2. Search lecture transcripts via transcript_fts.
	segRows, err := r.store.DB().QueryContext(ctx, `
		SELECT l.id, l.title, s.start_ms, s.raw_text, s.repaired_text, s.zh_translation
		FROM transcript_fts f
		JOIN transcript_segments s ON s.id = f.segment_id
		JOIN lectures l ON l.id = s.lecture_id
		WHERE l.course_id = ? AND transcript_fts MATCH ?
		ORDER BY bm25(transcript_fts)
		LIMIT ?`, courseID, ftsQ, half)
	if err == nil {
		defer segRows.Close()
		for segRows.Next() {
			var lecID, lecTitle, rawTxt, repTxt, zh string
			var startMS int64
			if segRows.Scan(&lecID, &lecTitle, &startMS, &rawTxt, &repTxt, &zh) == nil {
				text := strings.TrimSpace(repTxt)
				if text == "" {
					text = strings.TrimSpace(rawTxt)
				}
				if zh != "" {
					text = text + " (" + zh + ")"
				}
				sec := startMS / 1000
				hits = append(hits, KnowledgeHit{
					Kind:        "transcript",
					Citation:    fmt.Sprintf("[录音 %02d:%02d · %s]", sec/60, sec%60, lecTitle),
					Title:       lecTitle,
					Snippet:     text,
					LectureID:   lecID,
					TimestampMS: startMS,
				})
			}
		}
	}
	return hits, nil
}
