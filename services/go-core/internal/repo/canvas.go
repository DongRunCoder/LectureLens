package repo

import (
	"context"
	"database/sql"
	"errors"
)

type CanvasCourseSnapshot struct {
	Course Course
	Origin string
	Doc    Document
	Pages  []DocumentPage
	Items  []ExamItem
}

// ApplyCanvasCourseSnapshot publishes an entire school's course snapshot at
// once. The caller must have fetched all assignment pages, including an empty
// list when the school no longer has any assignments for this course.
func (r *Repository) ApplyCanvasCourseSnapshot(ctx context.Context, snap CanvasCourseSnapshot) (string, error) {
	course := snap.Course
	doc := snap.Doc
	now := nowRFC3339()
	err := r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		// Older rows have no origin. A matching generated homework link proves
		// which school owns the course without guessing from the numeric ID.
		err := tx.QueryRowContext(ctx, `
			SELECT c.id FROM courses c WHERE c.canvas_course_id = ? AND (
				c.canvas_origin = ? OR (c.canvas_origin = '' AND EXISTS (
					SELECT 1 FROM documents d WHERE d.course_id = c.id AND d.doc_type = 'homework'
						AND d.sha256 = ? AND lower(d.file_path) = lower(?)
				))
			) ORDER BY (c.canvas_origin <> '') DESC, c.created_at, c.id LIMIT 1`,
			course.CanvasCourseID, snap.Origin, doc.SHA256, doc.FilePath).Scan(&course.ID)
		if errors.Is(err, sql.ErrNoRows) {
			course.ID, err = newUUID()
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO courses (
				id, code, title, term, syllabus_summary, skill_id, canvas_course_id, canvas_origin, canvas_synced_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, course.ID, course.Code, course.Title, course.Term,
				course.SyllabusSummary, course.SkillID, course.CanvasCourseID, snap.Origin, now, now, now)
		} else if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE courses SET canvas_origin = ?, syllabus_summary = ?,
				canvas_synced_at = ?, updated_at = ? WHERE id = ?`, snap.Origin, course.SyllabusSummary, now, now, course.ID)
		}
		if err != nil {
			return err
		}

		doc.CourseID = course.ID
		doc.PageCount = len(snap.Pages)
		doc.CreatedAt = now
		err = tx.QueryRowContext(ctx, `SELECT id FROM documents WHERE course_id = ? AND doc_type = 'homework'
			AND sha256 = ? AND lower(file_path) = lower(?) ORDER BY created_at, id LIMIT 1`,
			course.ID, doc.SHA256, doc.FilePath).Scan(&doc.ID)
		newPages := true
		if errors.Is(err, sql.ErrNoRows) {
			if doc.PageCount == 0 {
				return nil
			}
			doc.ID, err = newUUID()
			if err != nil {
				return err
			}
			if err := insertDocument(ctx, tx, doc); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			if _, err := tx.ExecContext(ctx, `UPDATE documents SET page_count = ?, file_path = ?, title = ? WHERE id = ?`,
				doc.PageCount, doc.FilePath, doc.Title, doc.ID); err != nil {
				return err
			}
			match, err := canvasPagesMatch(ctx, tx, doc.ID, snap.Pages)
			if err != nil {
				return err
			}
			newPages = !match
			if newPages {
				// Existing delete triggers also remove FTS and vector entries.
				if _, err := tx.ExecContext(ctx, `DELETE FROM document_pages WHERE document_id = ?`, doc.ID); err != nil {
					return err
				}
			}
		}
		if newPages {
			if _, err := insertDocumentPages(ctx, tx, doc.ID, snap.Pages); err != nil {
				return err
			}
		}
		if _, err := replaceDocumentExamItems(ctx, tx, course.ID, doc.ID, snap.Items); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM exam_analyses WHERE course_id = ?`, course.ID)
		return err
	})
	return course.ID, err
}

func canvasPagesMatch(ctx context.Context, tx *sql.Tx, docID string, pages []DocumentPage) (bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT page_no, raw_text FROM document_pages WHERE document_id = ? ORDER BY page_no`, docID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var no int
		var raw string
		if err := rows.Scan(&no, &raw); err != nil {
			return false, err
		}
		if n >= len(pages) || no != pages[n].PageNo || raw != pages[n].RawText {
			return false, nil
		}
		n++
	}
	return n == len(pages), rows.Err()
}
