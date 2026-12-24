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
	ExtractionRevision int    `json:"extraction_revision,omitempty"`
	ExtractionSource   string `json:"extraction_source,omitempty"`
	Revision           int    `json:"revision"`
	IsActive           bool   `json:"is_active"`
	ReplaceDocumentID  string `json:"replace_document_id,omitempty"`
	PageFrom           int    `json:"page_from"`
	PageTo             int    `json:"page_to"`
	ID                 string `json:"id"`
	CourseID           string `json:"course_id"`
	LectureID          string `json:"lecture_id,omitempty"`
	DocType            string `json:"doc_type"`
	Title              string `json:"title"`
	YearTerm           string `json:"year_term"`
	FilePath           string `json:"file_path"`
	SHA256             string `json:"sha256"`
	PageCount          int    `json:"page_count"`
	ParseStatus        string `json:"parse_status"`
	CreatedAt          string `json:"created_at"`
}

type DocumentPage struct {
	OralInsightZh        string   `json:"oral_insight_zh,omitempty"`
	LeaseToken           string   `json:"-"`
	Generation           int      `json:"-"`
	Revision             int      `json:"-"`
	CleanText            string   `json:"clean_text"`
	SlideTitle           string   `json:"slide_title"`
	IsOverlayFrame       bool     `json:"is_overlay_frame"`
	RepresentativePageNo int      `json:"representative_page_no,omitempty"`
	ID                   string   `json:"id"`
	DocumentID           string   `json:"document_id"`
	PageNo               int      `json:"page_no"`
	RawText              string   `json:"raw_text"`
	EnhancedMarkdown     string   `json:"enhanced_markdown"`
	NeedsVision          bool     `json:"needs_vision"`
	VisionStatus         string   `json:"vision_status"`
	Keywords             []string `json:"keywords"`
}

func (r *Repository) FindDocumentBySHA256(ctx context.Context, courseID, docType, sha256Hex string) (Document, bool, error) {
	var d Document
	err := r.store.DB().QueryRowContext(ctx, `
		SELECT id, course_id, COALESCE(lecture_id, ''), doc_type, title, year_term, file_path, sha256, page_count, parse_status, created_at,revision,is_active,replace_document_id,page_from,page_to,extraction_revision,extraction_source
		FROM documents WHERE course_id = ? AND doc_type = ? AND sha256 = ? AND is_active=1 LIMIT 1`,
		courseID, docType, sha256Hex).Scan(
		&d.ID, &d.CourseID, &d.LectureID, &d.DocType, &d.Title, &d.YearTerm, &d.FilePath, &d.SHA256, &d.PageCount, &d.ParseStatus, &d.CreatedAt, &d.Revision, &d.IsActive, &d.ReplaceDocumentID, &d.PageFrom, &d.PageTo, &d.ExtractionRevision, &d.ExtractionSource,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Document{}, false, nil
	}
	if err != nil {
		return Document{}, false, err
	}
	return d, true, nil
}

func (r *Repository) FindReusableDocument(ctx context.Context, requested Document) (Document, bool, error) {
	var d Document
	err := r.store.DB().QueryRowContext(ctx, `
		SELECT id, course_id, COALESCE(lecture_id, ''), doc_type, title, year_term, file_path, sha256, page_count, parse_status, created_at,revision,is_active,replace_document_id,page_from,page_to,extraction_revision,extraction_source
		FROM documents WHERE course_id = ? AND sha256 = ? AND page_from=? AND page_to=? AND (is_active=1 OR (replace_document_id=? AND replace_document_id!='')) AND parse_status IN ('pending', 'partial', 'ready', 'failed')
		ORDER BY (replace_document_id=?) DESC,(COALESCE(lecture_id, '') = ? AND doc_type = ?) DESC,
		         CASE parse_status WHEN 'ready' THEN 0 WHEN 'partial' THEN 1 ELSE 2 END, created_at DESC, id LIMIT 1`,
		requested.CourseID, requested.SHA256, max(1, requested.PageFrom), requested.PageTo, requested.ReplaceDocumentID, requested.ReplaceDocumentID, requested.LectureID, requested.DocType).Scan(
		&d.ID, &d.CourseID, &d.LectureID, &d.DocType, &d.Title, &d.YearTerm, &d.FilePath, &d.SHA256, &d.PageCount, &d.ParseStatus, &d.CreatedAt, &d.Revision, &d.IsActive, &d.ReplaceDocumentID, &d.PageFrom, &d.PageTo, &d.ExtractionRevision, &d.ExtractionSource,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Document{}, false, nil
	}
	return d, err == nil, err
}

type documentScopeQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func validateDocumentScope(ctx context.Context, q documentScopeQuery, doc Document) error {
	if doc.PageFrom < 0 || doc.PageFrom > 100000 || doc.PageTo < 0 || doc.PageTo > 100000 || doc.PageTo > 0 && (doc.PageTo < doc.PageFrom || doc.PageTo-max(1, doc.PageFrom) >= 300) {
		return ErrInvalidInput
	}
	if doc.ReplaceDocumentID != "" {
		var matches bool
		err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM documents WHERE id=? AND course_id=? AND COALESCE(lecture_id,'')=? AND doc_type=? AND is_active=1)`, doc.ReplaceDocumentID, doc.CourseID, doc.LectureID, doc.DocType).Scan(&matches)
		if err != nil {
			return err
		}
		if !matches {
			return ErrInvalidInput
		}
	}
	var exists bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM courses WHERE id = ?)`, doc.CourseID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	if doc.LectureID != "" {
		if err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM lectures WHERE id = ? AND course_id = ?)`, doc.LectureID, doc.CourseID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("%w: lecture must belong to this course", ErrInvalidInput)
		}
	}
	return nil
}

func (r *Repository) ValidateDocumentUpload(ctx context.Context, doc Document) error {
	if err := validateDocumentType(doc.DocType); err != nil {
		return err
	}
	if _, err := cleanText(doc.Title, 180, true); err != nil {
		return err
	}
	return validateDocumentScope(ctx, r.store.DB(), doc)
}

func validateDocumentType(docType string) error {
	switch docType {
	case "slides", "homework", "past_exam", "study_guide", "syllabus":
		return nil
	default:
		return fmt.Errorf("%w: unsupported doc_type", ErrInvalidInput)
	}
}

func (r *Repository) CreateDocumentWithPages(ctx context.Context, doc Document, pages []DocumentPage) (Document, []DocumentPage, error) {
	return r.createDocumentWithPages(ctx, doc, pages, false)
}

func (r *Repository) CreateUploadedDocument(ctx context.Context, doc Document, pages []DocumentPage) (Document, []DocumentPage, error) {
	return r.createDocumentWithPages(ctx, doc, pages, true)
}

func (r *Repository) createDocumentWithPages(ctx context.Context, doc Document, pages []DocumentPage, process bool) (Document, []DocumentPage, error) {
	if err := validateDocumentType(doc.DocType); err != nil {
		return Document{}, nil, err
	}
	title, err := cleanText(doc.Title, 180, true)
	if err != nil {
		return Document{}, nil, err
	}
	doc.Title = title
	doc.LectureID = strings.TrimSpace(doc.LectureID)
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
	doc.PageFrom = max(1, doc.PageFrom)
	doc.Revision = 1
	doc.IsActive = doc.ReplaceDocumentID == ""
	if doc.ParseStatus == "" {
		doc.ParseStatus = "ready"
	}
	if process {
		switch {
		case len(pages) == 0:
			doc.ParseStatus = "pending"
		default:
			doc.ParseStatus = "ready"
			for _, p := range pages {
				if p.NeedsVision && strings.TrimSpace(p.EnhancedMarkdown) == "" {
					doc.ParseStatus = "partial"
					break
				}
			}
		}
	}

	outPages := make([]DocumentPage, 0, len(pages))
	err = r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		if err := validateDocumentScope(ctx, tx, doc); err != nil {
			return err
		}
		if doc.ReplaceDocumentID != "" {
			if err := tx.QueryRowContext(ctx, "SELECT revision+1 FROM documents WHERE id=?", doc.ReplaceDocumentID).Scan(&doc.Revision); err != nil {
				return err
			}
		}
		if err := insertDocument(ctx, tx, doc); err != nil {
			return err
		}
		outPages, err = insertDocumentPages(ctx, tx, doc.ID, pages)
		if err == nil && doc.ParseStatus == "ready" && doc.ReplaceDocumentID != "" {
			err = activateDocument(ctx, tx, doc.ID)
			doc.IsActive = err == nil
		}
		if err != nil || !process || doc.ParseStatus == "ready" {
			return err
		}
		return queueDocumentProcessing(ctx, tx, doc)
	})
	return doc, outPages, err
}

func insertDocument(ctx context.Context, tx *sql.Tx, doc Document) error {
	var lectureID any
	if doc.LectureID != "" {
		lectureID = doc.LectureID
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO documents (id, course_id, lecture_id, doc_type, title, year_term, file_path, sha256, page_count, parse_status, created_at,revision,is_active,replace_document_id,page_from,page_to)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		doc.ID, doc.CourseID, lectureID, doc.DocType, doc.Title, doc.YearTerm, doc.FilePath, doc.SHA256, doc.PageCount, doc.ParseStatus, doc.CreatedAt, max(1, doc.Revision), doc.ReplaceDocumentID == "", doc.ReplaceDocumentID, max(1, doc.PageFrom), doc.PageTo)
	return err
}

func insertDocumentPages(ctx context.Context, tx *sql.Tx, documentID string, pages []DocumentPage) ([]DocumentPage, error) {
	outPages := make([]DocumentPage, 0, len(pages))
	for _, p := range pages {
		pid, err := newUUID()
		if err != nil {
			return nil, err
		}
		p.ID = pid
		p.DocumentID = documentID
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
				INSERT INTO document_pages (id, document_id, page_no, raw_text, enhanced_markdown, needs_vision, vision_status, keywords_json,clean_text,slide_title,is_overlay_frame,representative_page_no)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?,?,?,?,?)`,
			p.ID, p.DocumentID, p.PageNo, p.RawText, p.EnhancedMarkdown, nv, p.VisionStatus, string(kwBytes), p.CleanText, p.SlideTitle, p.IsOverlayFrame, p.RepresentativePageNo); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `
				INSERT INTO document_pages_fts (page_id, document_id, raw_text, enhanced_markdown)
				VALUES (?, ?, ?, ?)`, p.ID, p.DocumentID, p.RawText, p.EnhancedMarkdown); err != nil {
			return nil, err
		}
		outPages = append(outPages, p)
	}
	return outPages, nil
}

func (r *Repository) ListDocuments(ctx context.Context, courseID, lectureID, docType string) ([]Document, error) {
	return listDocuments(ctx, r.store.DB(), courseID, lectureID, docType)
}

func listDocuments(ctx context.Context, reader rowsQueryer, courseID, lectureID, docType string) ([]Document, error) {
	query := `SELECT id, course_id, COALESCE(lecture_id, ''), doc_type, title, year_term, file_path, sha256, page_count, parse_status, created_at,revision,is_active,replace_document_id,page_from,page_to,extraction_revision,extraction_source
	          FROM documents WHERE course_id = ? AND is_active=1`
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

	rows, err := reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Document, 0)
	for rows.Next() {
		var d Document
		if err := rows.Scan(&d.ID, &d.CourseID, &d.LectureID, &d.DocType, &d.Title, &d.YearTerm, &d.FilePath, &d.SHA256, &d.PageCount, &d.ParseStatus, &d.CreatedAt, &d.Revision, &d.IsActive, &d.ReplaceDocumentID, &d.PageFrom, &d.PageTo, &d.ExtractionRevision, &d.ExtractionSource); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (r *Repository) GetDocument(ctx context.Context, docID string) (Document, error) {
	var d Document
	err := r.store.DB().QueryRowContext(ctx, `
		SELECT id, course_id, COALESCE(lecture_id, ''), doc_type, title, year_term, file_path, sha256, page_count, parse_status, created_at,revision,is_active,replace_document_id,page_from,page_to,extraction_revision,extraction_source
		FROM documents WHERE id = ?`, docID).Scan(
		&d.ID, &d.CourseID, &d.LectureID, &d.DocType, &d.Title, &d.YearTerm, &d.FilePath, &d.SHA256, &d.PageCount, &d.ParseStatus, &d.CreatedAt, &d.Revision, &d.IsActive, &d.ReplaceDocumentID, &d.PageFrom, &d.PageTo, &d.ExtractionRevision, &d.ExtractionSource,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Document{}, ErrNotFound
	}
	return d, err
}

func (r *Repository) ListDocumentPages(ctx context.Context, docID string) ([]DocumentPage, error) {
	return listDocumentPages(ctx, r.store.DB(), docID)
}

func listDocumentPages(ctx context.Context, reader rowsQueryer, docID string) ([]DocumentPage, error) {
	rows, err := reader.QueryContext(ctx, `
		SELECT id, document_id, page_no, raw_text, enhanced_markdown, needs_vision, vision_status, keywords_json,clean_text,slide_title,is_overlay_frame,representative_page_no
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
		if err := rows.Scan(&p.ID, &p.DocumentID, &p.PageNo, &p.RawText, &p.EnhancedMarkdown, &nv, &p.VisionStatus, &kwJSON, &p.CleanText, &p.SlideTitle, &p.IsOverlayFrame, &p.RepresentativePageNo); err != nil {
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
	return r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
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

func activateDocument(ctx context.Context, tx *sql.Tx, id string) error {
	var parent string
	var active bool
	if err := tx.QueryRowContext(ctx, "SELECT replace_document_id,is_active FROM documents WHERE id=?", id).Scan(&parent, &active); err != nil {
		return err
	}
	if active || parent == "" {
		return nil
	}
	result, err := tx.ExecContext(ctx, "UPDATE documents SET is_active=0 WHERE id=? AND is_active=1", parent)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrResultInputsChanged
	}
	_, err = tx.ExecContext(ctx, "UPDATE documents SET is_active=1,index_revision=index_revision+1 WHERE id=?", id)
	return err
}

// StudyText prioritizes reconstructed formulas and the cleaned page. The
// original remains available for comparison and for pages without either.
func (p DocumentPage) StudyText() string {
	clean := strings.TrimSpace(p.CleanText)
	enhanced := strings.TrimSpace(p.EnhancedMarkdown)
	if enhanced != "" {
		if clean != "" && !strings.Contains(enhanced, clean) {
			return enhanced + "\n\n" + clean
		}
		return enhanced
	}
	if clean != "" {
		return clean
	}
	return strings.TrimSpace(p.RawText)
}
