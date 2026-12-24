package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/memory"
)

type TopicMastery struct {
	ID                 string   `json:"id"`
	CourseID           string   `json:"course_id"`
	Topic              string   `json:"topic"`
	MasteryScore       float64  `json:"mastery_score"`
	Status             string   `json:"status"`          // weak | learning | mastered
	ManualOverride     string   `json:"manual_override"` // "" | force_mastered | force_weak
	Attempts           int      `json:"attempts"`
	CorrectCount       int      `json:"correct_count"`
	PartialCount       int      `json:"partial_count"`
	WrongCount         int      `json:"wrong_count"`
	ConsecutiveCorrect int      `json:"consecutive_correct"`
	ErrorPatterns      []string `json:"error_patterns"`
	FSRSStability      float64  `json:"fsrs_stability"`
	FSRSDifficulty     float64  `json:"fsrs_difficulty"`
	FSRSLapses         int      `json:"fsrs_lapses"`
	NextReviewAt       string   `json:"next_review_at"`
	Retrievability     float64  `json:"retrievability"`
	DueForReview       bool     `json:"due_for_review"`
	LastPracticedAt    string   `json:"last_practiced_at"`
	UpdatedAt          string   `json:"updated_at"`
}

type PracticeAttempt struct {
	ID            string   `json:"id"`
	CourseID      string   `json:"course_id"`
	MockExamID    string   `json:"mock_exam_id"`
	QuestionID    string   `json:"question_id"`
	TopicTags     []string `json:"topic_tags"`
	UserAnswer    string   `json:"user_answer"`
	GradingMode   string   `json:"grading_mode"` // self | ai
	Outcome       string   `json:"outcome"`      // mastered | partial | wrong
	Score         float64  `json:"score"`        // 0..100
	ErrorPattern  string   `json:"error_pattern"`
	AIFeedback    string   `json:"ai_feedback"`
	GradingBasis  string   `json:"grading_basis,omitempty"`
	NeedsReview   bool     `json:"needs_review,omitempty"`
	CodeActStatus string   `json:"codeact_status,omitempty"`
	CreatedAt     string   `json:"created_at"`
}

func ValidateMasteryTopic(topic string) (string, error) {
	return cleanText(topic, 120, true)
}

func (r *Repository) ListTopicMastery(ctx context.Context, courseID string) ([]TopicMastery, error) {
	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT id, course_id, topic, mastery_score, status, manual_override, attempts,
		       correct_count, partial_count, wrong_count, consecutive_correct,
		       error_patterns_json, fsrs_stability, fsrs_difficulty, fsrs_lapses,
		       next_review_at, retrievability, last_practiced_at, updated_at
		FROM topic_mastery WHERE course_id = ?
		ORDER BY mastery_score ASC, topic ASC`, courseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now().UTC()
	out := make([]TopicMastery, 0)
	for rows.Next() {
		var m TopicMastery
		var epJSON string
		if err := rows.Scan(
			&m.ID, &m.CourseID, &m.Topic, &m.MasteryScore, &m.Status, &m.ManualOverride,
			&m.Attempts, &m.CorrectCount, &m.PartialCount, &m.WrongCount,
			&m.ConsecutiveCorrect, &epJSON, &m.FSRSStability, &m.FSRSDifficulty, &m.FSRSLapses,
			&m.NextReviewAt, &m.Retrievability, &m.LastPracticedAt, &m.UpdatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(epJSON), &m.ErrorPatterns)
		if m.ErrorPatterns == nil {
			m.ErrorPatterns = []string{}
		}
		eval := memory.EvaluateCurrentFSRS(m.FSRSStability, m.FSRSDifficulty, m.FSRSLapses, m.LastPracticedAt, m.NextReviewAt, now)
		m.Retrievability = eval.Retrievability
		m.DueForReview = eval.DueForReview
		out = append(out, m)
	}
	return out, rows.Err()
}

func (r *Repository) ListPracticeAttempts(ctx context.Context, mockExamID string) ([]PracticeAttempt, error) {
	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT id, course_id, mock_exam_id, question_id, topic_tags_json, user_answer,
		       grading_mode, outcome, score, error_pattern, ai_feedback, codeact_status, created_at
		FROM practice_attempts a WHERE a.mock_exam_id = ? AND EXISTS (
			SELECT 1 FROM mock_exams m WHERE m.id = a.mock_exam_id AND m.course_id = a.course_id
		) ORDER BY a.created_at DESC, a.rowid DESC`, mockExamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PracticeAttempt, 0)
	for rows.Next() {
		var a PracticeAttempt
		var tagsJSON string
		if err := rows.Scan(
			&a.ID, &a.CourseID, &a.MockExamID, &a.QuestionID, &tagsJSON, &a.UserAnswer,
			&a.GradingMode, &a.Outcome, &a.Score, &a.ErrorPattern, &a.AIFeedback, &a.CodeActStatus, &a.CreatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(tagsJSON), &a.TopicTags)
		if a.TopicTags == nil {
			a.TopicTags = []string{}
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *Repository) RecordPracticeAttemptAndEvolve(ctx context.Context, attempt PracticeAttempt) (PracticeAttempt, []TopicMastery, error) {
	return r.RecordPracticeAttemptAndEvolveGuarded(ctx, attempt, nil)
}

func (r *Repository) RecordPracticeAttemptAndEvolveGuarded(ctx context.Context, attempt PracticeAttempt, guard *ResultGuard) (PracticeAttempt, []TopicMastery, error) {
	switch attempt.Outcome {
	case "mastered", "partial", "wrong":
	default:
		return PracticeAttempt{}, nil, fmt.Errorf("%w: invalid outcome", ErrInvalidInput)
	}
	if attempt.GradingMode == "" {
		attempt.GradingMode = "self"
	}
	id, err := newUUID()
	if err != nil {
		return PracticeAttempt{}, nil, err
	}
	now := nowRFC3339()
	attempt.ID = id
	attempt.CreatedAt = now
	if attempt.TopicTags == nil {
		attempt.TopicTags = []string{}
	}
	tagsJSON, _ := json.Marshal(attempt.TopicTags)

	evolved := make([]TopicMastery, 0, len(attempt.TopicTags))
	if guard == nil {
		guard = r.NewResultGuard(nil)
	}
	err = guard.Write(ctx, func(tx *sql.Tx) error {
		var examCourseID string
		err := tx.QueryRowContext(ctx, `SELECT course_id FROM mock_exams WHERE id = ?`, attempt.MockExamID).Scan(&examCourseID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && examCourseID != attempt.CourseID {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO practice_attempts
			(id, course_id, mock_exam_id, question_id, topic_tags_json, user_answer, grading_mode, outcome, score, error_pattern, ai_feedback, codeact_status, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			attempt.ID, attempt.CourseID, attempt.MockExamID, attempt.QuestionID, string(tagsJSON),
			attempt.UserAnswer, attempt.GradingMode, attempt.Outcome, attempt.Score,
			attempt.ErrorPattern, attempt.AIFeedback, attempt.CodeActStatus, attempt.CreatedAt); err != nil {
			return err
		}

		seen := map[string]bool{}
		for _, rawTopic := range attempt.TopicTags {
			topic := strings.TrimSpace(rawTopic)
			if topic == "" {
				continue
			}
			m, err := loadOrInitMasteryTx(ctx, tx, attempt.CourseID, topic, now)
			if err != nil {
				return err
			}
			if seen[m.ID] {
				continue
			}
			seen[m.ID] = true
			evolveMastery(&m, attempt.Outcome, attempt.ErrorPattern, now)
			epJSON, _ := json.Marshal(m.ErrorPatterns)
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO topic_mastery
				(id, course_id, topic, mastery_score, status, manual_override, attempts, correct_count, partial_count, wrong_count, consecutive_correct, error_patterns_json, fsrs_stability, fsrs_difficulty, fsrs_lapses, next_review_at, retrievability, last_practiced_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(course_id, topic) DO UPDATE SET
					mastery_score = excluded.mastery_score,
					status = excluded.status,
					manual_override = excluded.manual_override,
					attempts = excluded.attempts,
					correct_count = excluded.correct_count,
					partial_count = excluded.partial_count,
					wrong_count = excluded.wrong_count,
					consecutive_correct = excluded.consecutive_correct,
					error_patterns_json = excluded.error_patterns_json,
					fsrs_stability = excluded.fsrs_stability,
					fsrs_difficulty = excluded.fsrs_difficulty,
					fsrs_lapses = excluded.fsrs_lapses,
					next_review_at = excluded.next_review_at,
					retrievability = excluded.retrievability,
					last_practiced_at = excluded.last_practiced_at,
					updated_at = excluded.updated_at`,
				m.ID, m.CourseID, m.Topic, m.MasteryScore, m.Status, m.ManualOverride,
				m.Attempts, m.CorrectCount, m.PartialCount, m.WrongCount,
				m.ConsecutiveCorrect, string(epJSON), m.FSRSStability, m.FSRSDifficulty, m.FSRSLapses,
				m.NextReviewAt, m.Retrievability, m.LastPracticedAt, m.UpdatedAt); err != nil {
				return err
			}
			evolved = append(evolved, m)
		}
		return nil
	})
	return attempt, evolved, err
}

func loadOrInitMasteryTx(ctx context.Context, tx *sql.Tx, courseID, topic, now string) (TopicMastery, error) {
	var m TopicMastery
	var epJSON string
	topic, err := resolveStoredMasteryTopic(ctx, tx, courseID, topic)
	if err != nil {
		return TopicMastery{}, err
	}
	err = tx.QueryRowContext(ctx, `
		SELECT id, course_id, topic, mastery_score, status, manual_override, attempts,
		       correct_count, partial_count, wrong_count, consecutive_correct,
		       error_patterns_json, fsrs_stability, fsrs_difficulty, fsrs_lapses,
		       next_review_at, retrievability, last_practiced_at, updated_at
		FROM topic_mastery WHERE course_id = ? AND topic = ?`, courseID, topic).Scan(
		&m.ID, &m.CourseID, &m.Topic, &m.MasteryScore, &m.Status, &m.ManualOverride,
		&m.Attempts, &m.CorrectCount, &m.PartialCount, &m.WrongCount,
		&m.ConsecutiveCorrect, &epJSON, &m.FSRSStability, &m.FSRSDifficulty, &m.FSRSLapses,
		&m.NextReviewAt, &m.Retrievability, &m.LastPracticedAt, &m.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		id, err := newUUID()
		if err != nil {
			return TopicMastery{}, err
		}
		return TopicMastery{
			ID: id, CourseID: courseID, Topic: topic,
			MasteryScore: 0.45, Status: "learning", ErrorPatterns: []string{},
			FSRSStability: 1.5, FSRSDifficulty: 5.0, Retrievability: 0.9, UpdatedAt: now,
		}, nil
	}
	if err != nil {
		return TopicMastery{}, err
	}
	_ = json.Unmarshal([]byte(epJSON), &m.ErrorPatterns)
	if m.ErrorPatterns == nil {
		m.ErrorPatterns = []string{}
	}
	return m, nil
}

func evolveMastery(m *TopicMastery, outcome, errPattern, now string) {
	prevPracticed := m.LastPracticedAt
	nowTime, err := time.Parse(time.RFC3339, now)
	if err != nil {
		nowTime = time.Now().UTC()
	}
	fsrs := memory.UpdateFSRS(m.FSRSStability, m.FSRSDifficulty, m.FSRSLapses, outcome, prevPracticed, nowTime.Local())
	m.FSRSStability = fsrs.Stability
	m.FSRSDifficulty = fsrs.Difficulty
	m.FSRSLapses = fsrs.Lapses
	m.NextReviewAt = fsrs.NextReviewAt
	m.Retrievability = fsrs.Retrievability
	m.DueForReview = fsrs.DueForReview

	m.Attempts++
	m.LastPracticedAt = now
	m.UpdatedAt = now
	switch outcome {
	case "mastered":
		m.CorrectCount++
		m.ConsecutiveCorrect++
		m.MasteryScore = math.Min(1.0, m.MasteryScore+(1.0-m.MasteryScore)*0.48+0.15)
	case "partial":
		m.PartialCount++
		m.ConsecutiveCorrect = 0
		m.MasteryScore = math.Max(0.25, math.Min(0.72, m.MasteryScore*0.85+0.08))
	case "wrong":
		m.WrongCount++
		m.ConsecutiveCorrect = 0
		m.MasteryScore = math.Max(0.05, m.MasteryScore*0.55-0.12)
		if m.ManualOverride == "force_mastered" {
			// Real mistake revokes optimistic force_mastered override automatically!
			m.ManualOverride = ""
		}
	}
	m.MasteryScore = math.Round(m.MasteryScore*100) / 100

	if ep := strings.TrimSpace(errPattern); ep != "" && outcome != "mastered" {
		exists := false
		for _, old := range m.ErrorPatterns {
			if strings.EqualFold(old, ep) {
				exists = true
				break
			}
		}
		if !exists {
			m.ErrorPatterns = append(m.ErrorPatterns, ep)
			if len(m.ErrorPatterns) > 6 {
				m.ErrorPatterns = m.ErrorPatterns[len(m.ErrorPatterns)-6:]
			}
		}
	}

	switch m.ManualOverride {
	case "force_mastered":
		m.Status = "mastered"
	case "force_weak":
		m.Status = "weak"
	default:
		if (m.MasteryScore >= 0.80 && m.ConsecutiveCorrect >= 2) || m.MasteryScore >= 0.90 {
			m.Status = "mastered"
		} else if m.MasteryScore < 0.50 {
			m.Status = "weak"
		} else {
			m.Status = "learning"
		}
	}
}

func (r *Repository) UpdateTopicManualOverride(ctx context.Context, courseID, topic, action string) (TopicMastery, error) {
	cleanedTopic, err := ValidateMasteryTopic(topic)
	if err != nil {
		return TopicMastery{}, err
	}
	now := nowRFC3339()
	var updated TopicMastery
	err = r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		m, err := loadOrInitMasteryTx(ctx, tx, courseID, cleanedTopic, now)
		if err != nil {
			return err
		}
		switch action {
		case "force_mastered":
			m.ManualOverride = "force_mastered"
			m.Status = "mastered"
			m.MasteryScore = math.Max(m.MasteryScore, 0.92)
		case "force_weak":
			m.ManualOverride = "force_weak"
			m.Status = "weak"
			m.MasteryScore = math.Min(m.MasteryScore, 0.30)
			m.ConsecutiveCorrect = 0
		case "reset":
			m.ManualOverride = ""
			m.Status = "learning"
			m.MasteryScore = 0.45
			m.ConsecutiveCorrect = 0
			m.ErrorPatterns = []string{}
		default:
			return fmt.Errorf("%w: unsupported mastery action", ErrInvalidInput)
		}
		m.UpdatedAt = now
		epJSON, _ := json.Marshal(m.ErrorPatterns)
		_, err = tx.ExecContext(ctx, `
			INSERT INTO topic_mastery
			(id, course_id, topic, mastery_score, status, manual_override, attempts, correct_count, partial_count, wrong_count, consecutive_correct, error_patterns_json, last_practiced_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(course_id, topic) DO UPDATE SET
				mastery_score = excluded.mastery_score,
				status = excluded.status,
				manual_override = excluded.manual_override,
				consecutive_correct = excluded.consecutive_correct,
				error_patterns_json = excluded.error_patterns_json,
				updated_at = excluded.updated_at`,
			m.ID, m.CourseID, m.Topic, m.MasteryScore, m.Status, m.ManualOverride,
			m.Attempts, m.CorrectCount, m.PartialCount, m.WrongCount,
			m.ConsecutiveCorrect, string(epJSON), m.LastPracticedAt, m.UpdatedAt)
		updated = m
		return err
	})
	return updated, err
}

func (r *Repository) RecordTutorTopicOutcome(ctx context.Context, courseID, topic, outcome, errPattern string) (TopicMastery, error) {
	var updated TopicMastery
	err := r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		var err error
		updated, err = RecordTutorTopicOutcomeTx(ctx, tx, courseID, topic, outcome, errPattern)
		return err
	})
	return updated, err
}

// RecordTutorTopicOutcomeTx records an outcome in the caller's write transaction.
func RecordTutorTopicOutcomeTx(ctx context.Context, tx *sql.Tx, courseID, topic, outcome, errPattern string) (TopicMastery, error) {
	cleanedTopic, err := ValidateMasteryTopic(topic)
	if err != nil {
		// A session saved by an older build may already own a longer topic.
		// Its exact label is needed to settle without changing its identity.
		legacyTopic, legacyErr := cleanText(topic, 8*1024, true)
		if legacyErr != nil {
			return TopicMastery{}, err
		}
		var exists bool
		if queryErr := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM tutor_sessions WHERE course_id = ? AND topic = ?)", courseID, legacyTopic).Scan(&exists); queryErr != nil {
			return TopicMastery{}, queryErr
		}
		if !exists {
			return TopicMastery{}, err
		}
		cleanedTopic = legacyTopic
	}
	switch outcome {
	case "mastered", "partial", "wrong":
	default:
		return TopicMastery{}, fmt.Errorf("%w: invalid outcome", ErrInvalidInput)
	}
	now := nowRFC3339()
	m, err := loadOrInitMasteryTx(ctx, tx, courseID, cleanedTopic, now)
	if err != nil {
		return TopicMastery{}, err
	}
	evolveMastery(&m, outcome, errPattern, now)
	epJSON, _ := json.Marshal(m.ErrorPatterns)
	_, err = tx.ExecContext(ctx, `
		INSERT INTO topic_mastery
		(id, course_id, topic, mastery_score, status, manual_override, attempts, correct_count, partial_count, wrong_count, consecutive_correct, error_patterns_json, fsrs_stability, fsrs_difficulty, fsrs_lapses, next_review_at, retrievability, last_practiced_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(course_id, topic) DO UPDATE SET
			mastery_score = excluded.mastery_score,
			status = excluded.status,
			manual_override = excluded.manual_override,
			attempts = excluded.attempts,
			correct_count = excluded.correct_count,
			partial_count = excluded.partial_count,
			wrong_count = excluded.wrong_count,
			consecutive_correct = excluded.consecutive_correct,
			error_patterns_json = excluded.error_patterns_json,
			fsrs_stability = excluded.fsrs_stability,
			fsrs_difficulty = excluded.fsrs_difficulty,
			fsrs_lapses = excluded.fsrs_lapses,
			next_review_at = excluded.next_review_at,
			retrievability = excluded.retrievability,
			last_practiced_at = excluded.last_practiced_at,
			updated_at = excluded.updated_at`,
		m.ID, m.CourseID, m.Topic, m.MasteryScore, m.Status, m.ManualOverride,
		m.Attempts, m.CorrectCount, m.PartialCount, m.WrongCount,
		m.ConsecutiveCorrect, string(epJSON), m.FSRSStability, m.FSRSDifficulty, m.FSRSLapses,
		m.NextReviewAt, m.Retrievability, m.LastPracticedAt, m.UpdatedAt)
	return m, err
}
