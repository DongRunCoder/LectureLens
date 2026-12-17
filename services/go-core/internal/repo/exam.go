package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

type ExamItem struct {
	ID            string   `json:"id"`
	CourseID      string   `json:"course_id"`
	DocumentID    string   `json:"document_id"`
	DocType       string   `json:"doc_type,omitempty"`
	QuestionNo    string   `json:"question_no"`
	TopicTags     []string `json:"topic_tags"`
	QuestionType  string   `json:"question_type"`
	WeightScore   float64  `json:"weight_score"`
	ExtractedStem string   `json:"extracted_stem"`
	SourceRef     string   `json:"source_ref"`
}

type ExamAnalysis struct {
	ID                   string `json:"id"`
	CourseID             string `json:"course_id"`
	HeatmapJSON          string `json:"heatmap_json"`
	ProfessorProfileJSON string `json:"professor_profile_json"`
	CreatedAt            string `json:"created_at"`
}

type MockExam struct {
	ID            string `json:"id"`
	CourseID      string `json:"course_id"`
	Title         string `json:"title"`
	QuestionsJSON string `json:"questions_json"`
	RubricJSON    string `json:"rubric_json"`
	AnswersJSON   string `json:"answers_json"`
	CreatedAt     string `json:"created_at"`
}

func (r *Repository) ReplaceDocumentExamItems(ctx context.Context, courseID, documentID string, items []ExamItem) ([]ExamItem, error) {
	saved := make([]ExamItem, 0, len(items))
	err := r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM exam_items WHERE document_id = ?`, documentID); err != nil {
			return err
		}
		for _, it := range items {
			id, err := newUUID()
			if err != nil {
				return err
			}
			it.ID = id
			it.CourseID = courseID
			it.DocumentID = documentID
			if it.TopicTags == nil {
				it.TopicTags = []string{}
			}
			if it.WeightScore <= 0 {
				it.WeightScore = 1.0
			}
			tagsJSON, _ := json.Marshal(it.TopicTags)
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO exam_items (id, course_id, document_id, question_no, topic_tags_json, question_type, weight_score, extracted_stem, source_ref)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				it.ID, it.CourseID, it.DocumentID, it.QuestionNo, string(tagsJSON), it.QuestionType, it.WeightScore, it.ExtractedStem, it.SourceRef); err != nil {
				return err
			}
			saved = append(saved, it)
		}
		return nil
	})
	return saved, err
}

func (r *Repository) ListCourseExamItems(ctx context.Context, courseID string) ([]ExamItem, error) {
	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT e.id, e.course_id, e.document_id, COALESCE(d.doc_type, ''), e.question_no,
		       e.topic_tags_json, e.question_type, e.weight_score, e.extracted_stem, e.source_ref
		FROM exam_items e
		LEFT JOIN documents d ON d.id = e.document_id
		WHERE e.course_id = ?
		ORDER BY d.created_at DESC, e.question_no ASC`, courseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ExamItem, 0)
	for rows.Next() {
		var it ExamItem
		var tagsJSON string
		if err := rows.Scan(&it.ID, &it.CourseID, &it.DocumentID, &it.DocType, &it.QuestionNo, &tagsJSON, &it.QuestionType, &it.WeightScore, &it.ExtractedStem, &it.SourceRef); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(tagsJSON), &it.TopicTags)
		if it.TopicTags == nil {
			it.TopicTags = []string{}
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (r *Repository) SaveExamAnalysis(ctx context.Context, courseID, heatmapJSON, profileJSON string) (ExamAnalysis, error) {
	id, err := newUUID()
	if err != nil {
		return ExamAnalysis{}, err
	}
	a := ExamAnalysis{
		ID: id, CourseID: courseID,
		HeatmapJSON: heatmapJSON, ProfessorProfileJSON: profileJSON,
		CreatedAt: nowRFC3339(),
	}
	err = r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO exam_analyses (id, course_id, heatmap_json, professor_profile_json, created_at)
			VALUES (?, ?, ?, ?, ?)`, a.ID, a.CourseID, a.HeatmapJSON, a.ProfessorProfileJSON, a.CreatedAt)
		return err
	})
	return a, err
}

func (r *Repository) GetLatestExamAnalysis(ctx context.Context, courseID string) (ExamAnalysis, bool, error) {
	var a ExamAnalysis
	err := r.store.DB().QueryRowContext(ctx, `
		SELECT id, course_id, heatmap_json, professor_profile_json, created_at
		FROM exam_analyses WHERE course_id = ? ORDER BY created_at DESC LIMIT 1`, courseID).Scan(
		&a.ID, &a.CourseID, &a.HeatmapJSON, &a.ProfessorProfileJSON, &a.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ExamAnalysis{}, false, nil
	}
	if err != nil {
		return ExamAnalysis{}, false, err
	}
	return a, true, nil
}

func (r *Repository) CreateMockExam(ctx context.Context, m MockExam) (MockExam, error) {
	id, err := newUUID()
	if err != nil {
		return MockExam{}, err
	}
	m.ID = id
	if strings.TrimSpace(m.Title) == "" {
		m.Title = "Adaptive Mock Exam"
	}
	if m.AnswersJSON == "" {
		m.AnswersJSON = "{}"
	}
	m.CreatedAt = nowRFC3339()
	err = r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO mock_exams (id, course_id, title, questions_json, rubric_json, answers_json, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			m.ID, m.CourseID, m.Title, m.QuestionsJSON, m.RubricJSON, m.AnswersJSON, m.CreatedAt)
		return err
	})
	return m, err
}

func (r *Repository) ListMockExams(ctx context.Context, courseID string) ([]MockExam, error) {
	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT id, course_id, title, questions_json, rubric_json, answers_json, created_at
		FROM mock_exams WHERE course_id = ? ORDER BY created_at DESC LIMIT 20`, courseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]MockExam, 0)
	for rows.Next() {
		var m MockExam
		if err := rows.Scan(&m.ID, &m.CourseID, &m.Title, &m.QuestionsJSON, &m.RubricJSON, &m.AnswersJSON, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (r *Repository) GetMockExam(ctx context.Context, examID string) (MockExam, error) {
	var m MockExam
	err := r.store.DB().QueryRowContext(ctx, `
		SELECT id, course_id, title, questions_json, rubric_json, answers_json, created_at
		FROM mock_exams WHERE id = ?`, examID).Scan(
		&m.ID, &m.CourseID, &m.Title, &m.QuestionsJSON, &m.RubricJSON, &m.AnswersJSON, &m.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return MockExam{}, ErrNotFound
	}
	return m, err
}

func (r *Repository) ListCourseConfusedBookmarks(ctx context.Context, courseID string) ([]Bookmark, error) {
	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT b.id, b.lecture_id, b.tag, b.timestamp_ms, b.note, b.resolved, b.created_at
		FROM bookmarks b
		JOIN lectures l ON l.id = b.lecture_id
		WHERE l.course_id = ? AND b.tag = 'confused' AND b.resolved = 0
		ORDER BY b.created_at DESC`, courseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Bookmark, 0)
	for rows.Next() {
		var b Bookmark
		var res int
		if err := rows.Scan(&b.ID, &b.LectureID, &b.Tag, &b.TimestampMS, &b.Note, &res, &b.CreatedAt); err != nil {
			return nil, err
		}
		b.Resolved = res != 0
		out = append(out, b)
	}
	return out, rows.Err()
}

func (r *Repository) ListCourseSegments(ctx context.Context, courseID string, limit int) ([]TranscriptSegment, error) {
	if limit <= 0 {
		limit = 400
	}
	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT s.id, s.lecture_id, COALESCE(s.chunk_id, ''), s.seq_index, s.start_ms, s.end_ms,
		       s.raw_text, s.repaired_text, s.zh_translation, COALESCE(s.slide_page_id, ''),
		       s.repair_diff_json, s.repair_confidence, s.is_user_verified, s.created_at
		FROM transcript_segments s
		JOIN lectures l ON l.id = s.lecture_id
		WHERE l.course_id = ?
		ORDER BY s.created_at DESC LIMIT ?`, courseID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TranscriptSegment, 0)
	for rows.Next() {
		var s TranscriptSegment
		var ver int
		if err := rows.Scan(&s.ID, &s.LectureID, &s.ChunkID, &s.SeqIndex, &s.StartMS, &s.EndMS,
			&s.RawText, &s.RepairedText, &s.ZhTranslation, &s.SlidePageID, &s.RepairDiffJSON, &s.RepairConfidence, &ver, &s.CreatedAt); err != nil {
			return nil, err
		}
		s.IsUserVerified = ver != 0
		out = append(out, s)
	}
	return out, rows.Err()
}
