package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type Document struct {
	ID          string `json:"id"`
	CourseID    string `json:"course_id"`
	LectureID   string `json:"lecture_id,omitempty"`
	DocType     string `json:"doc_type"`
	Title       string `json:"title"`
	YearTerm    string `json:"year_term"`
	FilePath    string `json:"file_path"`
	SHA256      string `json:"sha256"`
	PageCount   int    `json:"page_count"`
	ParseStatus string `json:"parse_status"`
	CreatedAt   string `json:"created_at"`
}

type DocumentPage struct {
	ID               string   `json:"id"`
	DocumentID       string   `json:"document_id"`
	PageNo           int      `json:"page_no"`
	RawText          string   `json:"raw_text"`
	EnhancedMarkdown string   `json:"enhanced_markdown"`
	NeedsVision      bool     `json:"needs_vision"`
	VisionStatus     string   `json:"vision_status"`
	Keywords         []string `json:"keywords"`
}

func (r *Repository) FindDocumentBySHA256(ctx context.Context, courseID, docType, sha256Hex string) (Document, bool, error) {
	var d Document
	err := r.store.DB().QueryRowContext(ctx, `
		SELECT id, course_id, COALESCE(lecture_id, ''), doc_type, title, year_term, file_path, sha256, page_count, parse_status, created_at
		FROM documents WHERE course_id = ? AND doc_type = ? AND sha256 = ? LIMIT 1`,
		courseID, docType, sha256Hex).Scan(
		&d.ID, &d.CourseID, &d.LectureID, &d.DocType, &d.Title, &d.YearTerm, &d.FilePath, &d.SHA256, &d.PageCount, &d.ParseStatus, &d.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Document{}, false, nil
	}
	if err != nil {
		return Document{}, false, err
	}
	return d, true, nil
}

func (r *Repository) CreateDocumentWithPages(ctx context.Context, doc Document, pages []DocumentPage) (Document, []DocumentPage, error) {
	switch doc.DocType {
	case "slides", "homework", "past_exam", "study_guide", "syllabus":
	default:
		return Document{}, nil, fmt.Errorf("%w: unsupported doc_type", ErrInvalidInput)
	}
	title, err := cleanText(doc.Title, 180, true)
	if err != nil {
		return Document{}, nil, err
	}
	doc.Title = title
	if doc.ID == "" {
		id, err := newUUID()
		if err != nil {
			return Document{}, nil, err
		}
		doc.ID = id
	}
	if doc.CreatedAt == "" {
		doc.CreatedAt = nowRFC3339()
	}
	doc.PageCount = len(pages)
	if doc.ParseStatus == "" {
		doc.ParseStatus = "ready"
	}

	outPages := make([]DocumentPage, 0, len(pages))
	err = r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		var courseExists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM courses WHERE id = ?`, doc.CourseID).Scan(&courseExists); err != nil {
			return err
		}
		if courseExists == 0 {
			return ErrNotFound
		}
		var lecArg any
		if strings.TrimSpace(doc.LectureID) != "" {
			lecArg = doc.LectureID
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO documents (id, course_id, lecture_id, doc_type, title, year_term, file_path, sha256, page_count, parse_status, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			doc.ID, doc.CourseID, lecArg, doc.DocType, doc.Title, doc.YearTerm, doc.FilePath, doc.SHA256, doc.PageCount, doc.ParseStatus, doc.CreatedAt); err != nil {
			return err
		}
		for _, p := range pages {
			pid, err := newUUID()
			if err != nil {
				return err
			}
			p.ID = pid
			p.DocumentID = doc.ID
			if p.Keywords == nil {
				p.Keywords = []string{}
			}
			kwBytes, _ := json.Marshal(p.Keywords)
			nv := 0
			if p.NeedsVision {
				nv = 1
			}
			if p.VisionStatus == "" {
				p.VisionStatus = "none"
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO document_pages (id, document_id, page_no, raw_text, enhanced_markdown, needs_vision, vision_status, keywords_json)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				p.ID, p.DocumentID, p.PageNo, p.RawText, p.EnhancedMarkdown, nv, p.VisionStatus, string(kwBytes)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO document_pages_fts (page_id, document_id, raw_text, enhanced_markdown)
				VALUES (?, ?, ?, ?)`, p.ID, p.DocumentID, p.RawText, p.EnhancedMarkdown); err != nil {
				return err
			}
			outPages = append(outPages, p)
		}
		return nil
	})
	return doc, outPages, err
}

func (r *Repository) ListDocuments(ctx context.Context, courseID, lectureID, docType string) ([]Document, error) {
	query := `SELECT id, course_id, COALESCE(lecture_id, ''), doc_type, title, year_term, file_path, sha256, page_count, parse_status, created_at
	          FROM documents WHERE course_id = ?`
	args := []any{courseID}
	if lectureID != "" {
		query += ` AND (lecture_id = ? OR lecture_id IS NULL)`
		args = append(args, lectureID)
	}
	if docType != "" {
		query += ` AND doc_type = ?`
		args = append(args, docType)
	}
	query += ` ORDER BY created_at DESC`

	rows, err := r.store.DB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Document, 0)
	for rows.Next() {
		var d Document
		if err := rows.Scan(&d.ID, &d.CourseID, &d.LectureID, &d.DocType, &d.Title, &d.YearTerm, &d.FilePath, &d.SHA256, &d.PageCount, &d.ParseStatus, &d.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (r *Repository) GetDocument(ctx context.Context, docID string) (Document, error) {
	var d Document
	err := r.store.DB().QueryRowContext(ctx, `
		SELECT id, course_id, COALESCE(lecture_id, ''), doc_type, title, year_term, file_path, sha256, page_count, parse_status, created_at
		FROM documents WHERE id = ?`, docID).Scan(
		&d.ID, &d.CourseID, &d.LectureID, &d.DocType, &d.Title, &d.YearTerm, &d.FilePath, &d.SHA256, &d.PageCount, &d.ParseStatus, &d.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Document{}, ErrNotFound
	}
	return d, err
}

func (r *Repository) ListDocumentPages(ctx context.Context, docID string) ([]DocumentPage, error) {
	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT id, document_id, page_no, raw_text, enhanced_markdown, needs_vision, vision_status, keywords_json
		FROM document_pages WHERE document_id = ? ORDER BY page_no ASC`, docID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]DocumentPage, 0)
	for rows.Next() {
		var p DocumentPage
		var nv int
		var kwJSON string
		if err := rows.Scan(&p.ID, &p.DocumentID, &p.PageNo, &p.RawText, &p.EnhancedMarkdown, &nv, &p.VisionStatus, &kwJSON); err != nil {
			return nil, err
		}
		p.NeedsVision = nv != 0
		_ = json.Unmarshal([]byte(kwJSON), &p.Keywords)
		if p.Keywords == nil {
			p.Keywords = []string{}
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (r *Repository) DeleteDocument(ctx context.Context, docID string) error {
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		_, _ = tx.ExecContext(ctx, `DELETE FROM document_pages_fts WHERE document_id = ?`, docID)
		res, err := tx.ExecContext(ctx, `DELETE FROM documents WHERE id = ?`, docID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}
