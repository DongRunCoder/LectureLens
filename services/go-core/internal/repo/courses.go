package repo

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
)

var (
	ErrInvalidInput    = errors.New("invalid input")
	ErrNotFound        = errors.New("not found")
	ErrRecordingActive = errors.New("recording active")
)

type Course struct {
	ID              string `json:"id"`
	Code            string `json:"code"`
	Title           string `json:"title"`
	Term            string `json:"term"`
	LanguagePair    string `json:"language_pair"`
	SyllabusSummary string `json:"syllabus_summary"`
	SkillID         string `json:"skill_id"`
	CanvasCourseID  string `json:"canvas_course_id,omitempty"`
	CanvasSyncedAt  string `json:"canvas_synced_at,omitempty"`
	LectureCount    int    `json:"lecture_count"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

type Lecture struct {
	ID              string `json:"id"`
	CourseID        string `json:"course_id"`
	Title           string `json:"title"`
	SourceType      string `json:"source_type"`
	Status          string `json:"status"`
	DurationMS      int64  `json:"duration_ms"`
	AudioAutoDelete bool   `json:"audio_auto_delete"`
	BookmarkCount   int    `json:"bookmark_count"`
	ConfusedCount   int    `json:"confused_count"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

type Bookmark struct {
	ID          string `json:"id"`
	LectureID   string `json:"lecture_id"`
	Tag         string `json:"tag"`
	TimestampMS int64  `json:"timestamp_ms"`
	Note        string `json:"note"`
	Resolved    bool   `json:"resolved"`
	CreatedAt   string `json:"created_at"`
}

type Repository struct {
	usageFailures    atomic.Uint64
	extractionClaims sync.Map
	store            *db.Store
}

func New(store *db.Store) *Repository {
	return &Repository{store: store}
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func nowRFC3339() string { return time.Now().UTC().Format(time.RFC3339) }

func cleanText(s string, maxRunes int, required bool) (string, error) {
	if !utf8.ValidString(s) {
		return "", fmt.Errorf("%w: invalid utf-8", ErrInvalidInput)
	}
	trimmed := strings.TrimSpace(s)
	if required && trimmed == "" {
		return "", fmt.Errorf("%w: field is required", ErrInvalidInput)
	}
	if utf8.RuneCountInString(trimmed) > maxRunes {
		return "", fmt.Errorf("%w: exceeds %d characters", ErrInvalidInput, maxRunes)
	}
	return trimmed, nil
}

func (r *Repository) ListCourses(ctx context.Context) ([]Course, error) {
	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT c.id, c.code, c.title, c.term, c.language_pair, c.syllabus_summary,
		       c.skill_id, c.canvas_course_id, c.canvas_synced_at,
		       COUNT(l.id) AS lecture_count, c.created_at, c.updated_at
		FROM courses c
		LEFT JOIN lectures l ON l.course_id = c.id
		GROUP BY c.id
		ORDER BY c.updated_at DESC, c.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Course, 0)
	for rows.Next() {
		var c Course
		if err := rows.Scan(&c.ID, &c.Code, &c.Title, &c.Term, &c.LanguagePair, &c.SyllabusSummary, &c.SkillID, &c.CanvasCourseID, &c.CanvasSyncedAt, &c.LectureCount, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		if c.SkillID == "" {
			c.SkillID = "general-academic"
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *Repository) CreateCourse(ctx context.Context, code, title, term string) (Course, error) {
	return r.CreateCourseWithSkill(ctx, code, title, term, "general-academic")
}

func (r *Repository) CreateCourseWithSkill(ctx context.Context, code, title, term, skillID string) (Course, error) {
	cCode, err := cleanText(code, 32, true)
	if err != nil {
		return Course{}, err
	}
	cTitle, err := cleanText(title, 120, true)
	if err != nil {
		return Course{}, err
	}
	cTerm, err := cleanText(term, 40, false)
	if err != nil {
		return Course{}, err
	}
	cSkill, err := cleanText(skillID, 64, false)
	if err != nil {
		return Course{}, err
	}
	if cSkill == "" {
		cSkill = "general-academic"
	}
	id, err := newUUID()
	if err != nil {
		return Course{}, err
	}
	now := nowRFC3339()
	c := Course{ID: id, Code: cCode, Title: cTitle, Term: cTerm, LanguagePair: "en-zh", SkillID: cSkill, CreatedAt: now, UpdatedAt: now}
	err = r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO courses (id, code, title, term, language_pair, syllabus_summary, skill_id, canvas_course_id, canvas_synced_at, created_at, updated_at) VALUES (?, ?, ?, ?, ?, '', ?, '', '', ?, ?)`,
			c.ID, c.Code, c.Title, c.Term, c.LanguagePair, c.SkillID, c.CreatedAt, c.UpdatedAt)
		return err
	})
	return c, err
}

func (r *Repository) UpdateCourseSkill(ctx context.Context, courseID, skillID string) (Course, error) {
	cSkill, err := cleanText(skillID, 64, true)
	if err != nil {
		return Course{}, err
	}
	now := nowRFC3339()
	err = r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE courses SET skill_id = ?, updated_at = ? WHERE id = ?`, cSkill, now, courseID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		return Course{}, err
	}
	return r.GetCourse(ctx, courseID)
}

func (r *Repository) UpdateCourseCanvasMeta(ctx context.Context, courseID, canvasCourseID, syllabusSummary string) error {
	now := nowRFC3339()
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE courses
			SET canvas_course_id = ?, canvas_synced_at = ?,
			    syllabus_summary = CASE WHEN ? != '' THEN ? ELSE syllabus_summary END,
			    updated_at = ?
			WHERE id = ?`,
			canvasCourseID, now, syllabusSummary, syllabusSummary, now, courseID)
		return err
	})
}

func (r *Repository) DeleteCourse(ctx context.Context, id string) error {
	return r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		if err := ensureNotRecording(ctx, tx, `SELECT EXISTS(SELECT 1 FROM lectures WHERE status = 'recording' AND course_id = ?)`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM jobs WHERE job_type='snapshot_ocr' AND target_id IN(SELECT s.id FROM snapshots s JOIN lectures l ON l.id=s.lecture_id WHERE l.course_id=?)`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM jobs WHERE target_id=? AND job_type IN ('mock_exam','rag_index')`, id); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM courses WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (r *Repository) ListLectures(ctx context.Context, courseID string) ([]Lecture, error) {
	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT l.id, l.course_id, l.title, l.source_type, l.status, l.duration_ms, l.audio_auto_delete,
		       COUNT(b.id) AS bookmark_count,
		       COALESCE(SUM(CASE WHEN b.tag = 'confused' AND b.resolved = 0 THEN 1 ELSE 0 END), 0) AS confused_count,
		       l.created_at, l.updated_at
		FROM lectures l
		LEFT JOIN bookmarks b ON b.lecture_id = l.id
		WHERE l.course_id = ?
		GROUP BY l.id
		ORDER BY l.created_at DESC`, courseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Lecture, 0)
	for rows.Next() {
		var l Lecture
		var autoDel int
		if err := rows.Scan(&l.ID, &l.CourseID, &l.Title, &l.SourceType, &l.Status, &l.DurationMS, &autoDel, &l.BookmarkCount, &l.ConfusedCount, &l.CreatedAt, &l.UpdatedAt); err != nil {
			return nil, err
		}
		l.AudioAutoDelete = autoDel != 0
		out = append(out, l)
	}
	return out, rows.Err()
}

func (r *Repository) CreateLecture(ctx context.Context, courseID, title, sourceType string) (Lecture, error) {
	lTitle, err := cleanText(title, 160, true)
	if err != nil {
		return Lecture{}, err
	}
	if sourceType == "" {
		sourceType = "live"
	}
	switch sourceType {
	case "live", "upload", "panopto_vtt":
	default:
		return Lecture{}, fmt.Errorf("%w: unsupported source_type", ErrInvalidInput)
	}
	id, err := newUUID()
	if err != nil {
		return Lecture{}, err
	}
	now := nowRFC3339()
	lec := Lecture{ID: id, CourseID: courseID, Title: lTitle, SourceType: sourceType, Status: "created", CreatedAt: now, UpdatedAt: now}
	err = r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM courses WHERE id = ?`, courseID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrNotFound
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO lectures (id, course_id, title, source_type, status, duration_ms, audio_auto_delete, summary_markdown, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 0, 0, '', ?, ?)`,
			lec.ID, lec.CourseID, lec.Title, lec.SourceType, lec.Status, lec.CreatedAt, lec.UpdatedAt); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE courses SET updated_at = ? WHERE id = ?`, now, courseID)
		return err
	})
	return lec, err
}

func (r *Repository) DeleteLecture(ctx context.Context, id string) error {
	return r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		if err := ensureNotRecording(ctx, tx, `SELECT EXISTS(SELECT 1 FROM lectures WHERE status = 'recording' AND id = ?)`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM documents WHERE lecture_id = ? AND course_id = (SELECT course_id FROM lectures WHERE id = ?)`, id, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM jobs WHERE job_type='snapshot_ocr' AND target_id IN(SELECT id FROM snapshots WHERE lecture_id=?)`, id); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM lectures WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func ensureNotRecording(ctx context.Context, tx *sql.Tx, query, id string) error {
	var active bool
	if err := tx.QueryRowContext(ctx, query, id).Scan(&active); err != nil {
		return err
	}
	if active {
		return ErrRecordingActive
	}
	return nil
}
