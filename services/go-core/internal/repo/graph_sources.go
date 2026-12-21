package repo

import (
	"context"
	"database/sql"
	"errors"
)

type rowsQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

type GraphSources struct {
	Glossary          []GlossaryTerm
	Documents         []Document
	TeachingDocuments []Document
	Pages             [][]DocumentPage
	ExamItems         []ExamItem
}

// ReadGraphSources reads one course snapshot. Documents includes the full inventory
// so deleting a document outside the page sample still invalidates an old rebuild.
func ReadGraphSources(ctx context.Context, tx *sql.Tx, courseID string) (GraphSources, error) {
	var marker int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM courses WHERE id = ?`, courseID).Scan(&marker); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = ErrNotFound
		}
		return GraphSources{}, err
	}
	glossary, err := listCourseGlossary(ctx, tx, courseID)
	if err != nil {
		return GraphSources{}, err
	}
	docs, err := listDocuments(ctx, tx, courseID, "", "")
	if err != nil {
		return GraphSources{}, err
	}
	items, err := listCourseExamItems(ctx, tx, courseID)
	if err != nil {
		return GraphSources{}, err
	}
	teaching := make([]Document, 0, min(6, len(docs)))
	for _, doc := range docs {
		if doc.DocType != "past_exam" && doc.DocType != "homework" {
			teaching = append(teaching, doc)
			if len(teaching) == 6 {
				break
			}
		}
	}
	pages := make([][]DocumentPage, len(teaching))
	for i, doc := range teaching {
		all, err := listDocumentPages(ctx, tx, doc.ID)
		if err != nil {
			return GraphSources{}, err
		}
		count := min(16, len(all))
		pages[i] = make([]DocumentPage, count)
		for j := range pages[i] {
			index := j
			if len(all) > count {
				index = j * (len(all) - 1) / (count - 1)
			}
			pages[i][j] = all[index]
		}
	}
	return GraphSources{Glossary: glossary, Documents: docs, TeachingDocuments: teaching, Pages: pages, ExamItems: items[:min(12, len(items))]}, nil
}
