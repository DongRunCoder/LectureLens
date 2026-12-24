package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

const SnapshotJob = "snapshot_ocr"

type Snapshot struct {
	ProcessingStatus string `json:"processing_status"`
	Revision         int    `json:"revision"`
	JobID            string `json:"job_id,omitempty"`
	ErrorCode        string `json:"error_code,omitempty"`
	ID               string `json:"id"`
	LectureID        string `json:"lecture_id"`
	TimestampMS      int64  `json:"timestamp_ms"`
	ImagePath        string `json:"image_path"`
	OCRMarkdown      string `json:"ocr_markdown"`
	ParseSource      string `json:"parse_source"`
	CreatedAt        string `json:"created_at"`
}

type KnowledgeHit struct {
	Kind           string `json:"kind"` // slide | transcript
	SourceID       string `json:"source_id,omitempty"`
	DocumentID     string `json:"document_id,omitempty"`
	DocType        string `json:"doc_type,omitempty"`
	Citation       string `json:"citation"`
	Title          string `json:"title"`
	Snippet        string `json:"snippet"`
	SourceHeading  string `json:"-"`
	PageNo         int    `json:"page_no,omitempty"`
	LectureID      string `json:"lecture_id,omitempty"`
	TimestampMS    int64  `json:"timestamp_ms"`
	ChunkID        string `json:"chunk_id,omitempty"`
	StartMS        int64  `json:"start_ms"`
	EndMS          int64  `json:"end_ms"`
	SegmentIDs     string `json:"-"`
	sourceRevision [32]byte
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
	s.Revision = 1
	if s.ProcessingStatus == "" {
		s.ProcessingStatus = "saved"
	}
	if s.ParseSource == "" {
		s.ParseSource = "pending"
	}
	s.CreatedAt = nowRFC3339()
	err = r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM lectures WHERE id = ?`, s.LectureID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrNotFound
		}
		if s.ProcessingStatus == "queued" {
			params, _ := json.Marshal(s.LectureID)
			j, e := enqueueJob(ctx, tx, JobSpec{Type: SnapshotJob, Target: s.ID, Revision: "1", Parameters: string(params), Total: 1})
			if e != nil {
				return e
			}
			s.JobID = j.ID
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO snapshots (id, lecture_id, timestamp_ms, image_path, ocr_markdown, parse_source, created_at,processing_status,job_id)
			VALUES (?, ?, ?, ?, ?, ?, ?,?,?)`,
			s.ID, s.LectureID, s.TimestampMS, s.ImagePath, s.OCRMarkdown, s.ParseSource, s.CreatedAt, s.ProcessingStatus, s.JobID)
		return err
	})
	return s, err
}

func (r *Repository) ListSnapshots(ctx context.Context, lectureID string) ([]Snapshot, error) {
	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT id, lecture_id, timestamp_ms, image_path, ocr_markdown, parse_source, created_at,processing_status,revision,job_id,error_code
		FROM snapshots WHERE lecture_id = ? ORDER BY timestamp_ms ASC, created_at ASC`, lectureID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Snapshot, 0)
	for rows.Next() {
		var s Snapshot
		if err := rows.Scan(&s.ID, &s.LectureID, &s.TimestampMS, &s.ImagePath, &s.OCRMarkdown, &s.ParseSource, &s.CreatedAt, &s.ProcessingStatus, &s.Revision, &s.JobID, &s.ErrorCode); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (r *Repository) GetSnapshot(ctx context.Context, lectureID, snapID string) (Snapshot, error) {
	var s Snapshot
	err := r.store.DB().QueryRowContext(ctx, `
		SELECT id, lecture_id, timestamp_ms, image_path, ocr_markdown, parse_source, created_at,processing_status,revision,job_id,error_code
		FROM snapshots WHERE lecture_id = ? AND id = ?`, lectureID, snapID).Scan(
		&s.ID, &s.LectureID, &s.TimestampMS, &s.ImagePath, &s.OCRMarkdown, &s.ParseSource, &s.CreatedAt, &s.ProcessingStatus, &s.Revision, &s.JobID, &s.ErrorCode,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, ErrNotFound
	}
	return s, err
}

// RequirePreclassDocument protects both the preview and its glossary changes.
func (g *ResultGuard) RequirePreclassDocument(doc Document, pages []DocumentPage) {
	g.Require(func(ctx context.Context, tx *sql.Tx) error {
		var same bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM documents
			WHERE id = ? AND course_id = ? AND doc_type = 'slides' AND parse_status = 'ready' AND title = ?)`,
			doc.ID, doc.CourseID, doc.Title).Scan(&same)
		if err != nil {
			return err
		}
		if !same {
			return ErrResultInputsChanged
		}
		current, err := listDocumentPages(ctx, tx, doc.ID)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(pages, current) {
			return ErrResultInputsChanged
		}
		return nil
	})
}

// RequireDraftInputs validates the context and each bookmark copied into a draft.
func (g *ResultGuard) RequireDraftInputs(course Course, lectureID string, bookmarks []Bookmark) {
	g.Require(func(ctx context.Context, tx *sql.Tx) error {
		var same bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM courses WHERE id = ? AND code = ? AND title = ?)`,
			course.ID, course.Code, course.Title).Scan(&same)
		if err != nil {
			return err
		}
		if !same {
			return ErrResultInputsChanged
		}
		if lectureID != "" {
			err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM lectures WHERE id = ? AND course_id = ?)`, lectureID, course.ID).Scan(&same)
			if err != nil {
				return err
			}
			if !same {
				return ErrResultInputsChanged
			}
		}
		for _, bookmark := range bookmarks {
			err := tx.QueryRowContext(ctx, `SELECT EXISTS(
				SELECT 1 FROM bookmarks b JOIN lectures l ON l.id = b.lecture_id
				WHERE b.id = ? AND l.course_id = ? AND b.lecture_id = ? AND b.tag = 'confused'
					AND b.resolved = 0 AND b.timestamp_ms = ? AND b.note = ? AND b.created_at = ?)`,
				bookmark.ID, course.ID, bookmark.LectureID, bookmark.TimestampMS, bookmark.Note, bookmark.CreatedAt).Scan(&same)
			if err != nil {
				return err
			}
			if !same {
				return ErrResultInputsChanged
			}
		}
		return nil
	})
}

// AddPreclassHotwords seeds the glossary without changing terms that a student
// already edited, or increasing their frequency on every preview.
func (r *Repository) AddPreclassHotwords(ctx context.Context, courseID, documentID string, candidates []GlossaryTerm, guard *ResultGuard) ([]GlossaryTerm, error) {
	saved := make([]GlossaryTerm, 0, len(candidates))
	err := guard.Write(ctx, func(tx *sql.Tx) error {
		var id string
		err := tx.QueryRowContext(ctx, `SELECT id FROM documents WHERE id = ? AND course_id = ? AND doc_type = 'slides' AND parse_status = 'ready'`,
			documentID, courseID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		for _, term := range candidates {
			en, enErr := cleanText(term.TermEn, 80, true)
			zh, zhErr := cleanText(term.TermZh, 80, false)
			explanation, expErr := cleanText(term.Explanation, 300, false)
			if enErr != nil || zhErr != nil || expErr != nil {
				continue
			}
			termID, err := newUUID()
			if err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO glossary_terms (id, course_id, term_en, term_zh, explanation, phonetic_hint, frequency)
				SELECT ?, ?, ?, ?, ?, '', 1 WHERE NOT EXISTS (
					SELECT 1 FROM glossary_terms WHERE course_id = ? AND term_en = ? COLLATE NOCASE
				)`, termID, courseID, en, zh, explanation, courseID, en)
			if err != nil {
				return err
			}
			count, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if count > 0 {
				saved = append(saved, GlossaryTerm{ID: termID, CourseID: courseID, TermEn: en, TermZh: zh, Explanation: explanation, Frequency: 1})
			}
		}
		return nil
	})
	return saved, err
}

var citationText = strings.NewReplacer("[", "［", "]", "］", "\n", " ", "\r", " ")

// KnowledgeCitation keeps the familiar short label unless another source in
// the course has the same title and page or the same displayed timestamp.
func (r *Repository) KnowledgeCitation(ctx context.Context, courseID string, hit KnowledgeHit) (string, error) {
	var label string
	var duplicate bool
	title := citationText.Replace(hit.Title)
	var err error
	if hit.Kind == "slide" {
		docType := hit.DocType
		if docType == "" {
			docType = "slides"
		}
		label = documentPageLabel(docType, title, hit.PageNo)
		err = r.store.DB().QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM documents d JOIN document_pages p ON p.document_id = d.id
			WHERE d.course_id = ? AND d.doc_type = ?
			  AND replace(replace(replace(replace(d.title, '[', '［'), ']', '］'), char(10), ' '), char(13), ' ') = ?
			  AND p.page_no = ? AND p.id != ?
		)`, courseID, docType, title, hit.PageNo, hit.SourceID).Scan(&duplicate)
	} else if hit.Kind == "snapshot" {
		sec := hit.TimestampMS / 1000
		label = fmt.Sprintf("快照 %02d:%02d · %s · %s", sec/60, sec%60, title, hit.SourceID)
	} else {
		sec := hit.TimestampMS / 1000
		label = fmt.Sprintf("录音 %02d:%02d · %s", sec/60, sec%60, title)
		err = r.store.DB().QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM lectures l JOIN transcript_segments t ON t.lecture_id = l.id
			WHERE l.course_id = ?
			  AND replace(replace(replace(replace(l.title, '[', '［'), ']', '］'), char(10), ' '), char(13), ' ') = ?
			  AND t.start_ms >= ? AND t.start_ms < ? AND t.id != ?
		)`, courseID, title, sec*1000, (sec+1)*1000, hit.SourceID).Scan(&duplicate)
	}
	if duplicate {
		label += " · " + hit.SourceID
	}
	return "[" + label + "]", err
}

func DocumentPageCitation(docType, title string, page int) string {
	return "[" + documentPageLabel(docType, citationText.Replace(title), page) + "]"
}

func documentPageLabel(docType, title string, page int) string {
	prefix := "Slide"
	switch docType {
	case "past_exam":
		prefix = "Past Exam"
	case "homework":
		prefix = "Homework"
	case "study_guide":
		prefix = "Study Guide"
	case "syllabus":
		prefix = "Syllabus"
	}
	return fmt.Sprintf("%s %d · %s", prefix, page, title)
}

func (r *Repository) FinishSnapshot(ctx context.Context, j Job, snap Snapshot, step JobStep) (Job, error) {
	return r.CommitJobStep(ctx, j, step, func(tx *sql.Tx) error {
		status := step.State
		if status == "done" {
			status = "ready"
		}
		res, err := tx.ExecContext(ctx, `UPDATE snapshots SET processing_status=?,error_code=?,parse_source=?,ocr_markdown=? WHERE id=? AND lecture_id=? AND revision=? AND job_id=?`, status, step.Reason, snap.ParseSource, snap.OCRMarkdown, j.TargetID, snap.LectureID, j.InputRevision, j.ID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return ErrJobConflict
		}
		return nil
	})
}
