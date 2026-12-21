package memory

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
)

var (
	ErrInvalidInput   = errors.New("invalid memory input")
	ErrNotFound       = errors.New("memory item not found")
	ErrCourseNotFound = errors.New("memory course not found")
)

type MemoryItem struct {
	ID            string  `json:"id"`
	CourseID      string  `json:"course_id"`
	Category      string  `json:"category"` // preference | weakness | misconception | phonetic_gap
	Content       string  `json:"content"`
	EvidenceCount int     `json:"evidence_count"`
	Confidence    float64 `json:"confidence"`
	LastSeenAt    string  `json:"last_seen_at"`
	CreatedAt     string  `json:"created_at"`
}

type CognitiveStore struct {
	store *db.Store
}

func NewCognitiveStore(store *db.Store) *CognitiveStore {
	return &CognitiveStore{store: store}
}

func (c *CognitiveStore) Remember(ctx context.Context, courseID, category, content string) (MemoryItem, error) {
	var item MemoryItem
	err := c.store.WriteTx(ctx, func(tx *sql.Tx) error {
		var err error
		item, err = RememberTx(ctx, tx, courseID, category, content)
		return err
	})
	return item, err
}

// RememberFromCourse checks the original course even when an item is saved globally.
func (c *CognitiveStore) RememberFromCourse(ctx context.Context, courseID string, global bool, category, content string) (MemoryItem, error) {
	courseID = strings.TrimSpace(courseID)
	if courseID == "" {
		return MemoryItem{}, ErrCourseNotFound
	}
	if !global {
		return c.Remember(ctx, courseID, category, content)
	}
	var item MemoryItem
	err := c.store.WriteTx(ctx, func(tx *sql.Tx) error {
		if err := checkMemoryCourse(ctx, tx, courseID); err != nil {
			return err
		}
		var err error
		item, err = rememberScopedTx(ctx, tx, "", category, content)
		return err
	})
	return item, err
}

// RememberTx consolidates memory in the caller's write transaction.
func RememberTx(ctx context.Context, tx *sql.Tx, courseID, category, content string) (MemoryItem, error) {
	courseID = strings.TrimSpace(courseID)
	if err := checkMemoryCourse(ctx, tx, courseID); err != nil {
		return MemoryItem{}, err
	}
	return rememberScopedTx(ctx, tx, courseID, category, content)
}

func checkMemoryCourse(ctx context.Context, tx *sql.Tx, courseID string) error {
	if courseID == "" {
		return nil
	}
	var exists bool
	err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM courses WHERE id = ?)", courseID).Scan(&exists)
	if err == nil && !exists {
		return ErrCourseNotFound
	}
	return err
}

func rememberScopedTx(ctx context.Context, tx *sql.Tx, courseID, category, content string) (MemoryItem, error) {
	switch category {
	case "preference", "weakness", "misconception", "phonetic_gap":
	default:
		category = "weakness"
	}
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return MemoryItem{}, ErrInvalidInput
	}
	if len([]rune(trimmed)) > 300 {
		trimmed = string([]rune(trimmed)[:300])
	}
	now := time.Now().UTC().Format(time.RFC3339)

	// Deduplicate exact or case-insensitive match within scope and boost confidence.
	var existing MemoryItem
	err := tx.QueryRowContext(ctx, `
		SELECT id, course_id, category, content, evidence_count, confidence, last_seen_at, created_at
		FROM user_memory_items
		WHERE course_id = ? AND category = ? AND lower(content) = lower(?) LIMIT 1`,
		courseID, category, trimmed).Scan(
		&existing.ID, &existing.CourseID, &existing.Category, &existing.Content,
		&existing.EvidenceCount, &existing.Confidence, &existing.LastSeenAt, &existing.CreatedAt,
	)
	if err == nil {
		existing.EvidenceCount++
		existing.Confidence = math.Min(0.99, math.Round((existing.Confidence+0.08)*100)/100)
		existing.LastSeenAt = now
		if _, err := tx.ExecContext(ctx, `
			UPDATE user_memory_items SET evidence_count = ?, confidence = ?, last_seen_at = ? WHERE id = ?`,
			existing.EvidenceCount, existing.Confidence, existing.LastSeenAt, existing.ID); err != nil {
			return MemoryItem{}, err
		}
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return MemoryItem{}, err
	}

	item := MemoryItem{
		ID:            genMemID(),
		CourseID:      courseID,
		Category:      category,
		Content:       trimmed,
		EvidenceCount: 1,
		Confidence:    0.75,
		LastSeenAt:    now,
		CreatedAt:     now,
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO user_memory_items (id, course_id, category, content, evidence_count, confidence, last_seen_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		item.ID, item.CourseID, item.Category, item.Content, item.EvidenceCount, item.Confidence, item.LastSeenAt, item.CreatedAt); err != nil {
		return MemoryItem{}, err
	}
	return item, nil
}

// GetItemTx reads a memory referenced by another record in the same transaction.
func GetItemTx(ctx context.Context, tx *sql.Tx, id string) (MemoryItem, error) {
	var item MemoryItem
	err := tx.QueryRowContext(ctx, `
		SELECT id, course_id, category, content, evidence_count, confidence, last_seen_at, created_at
		FROM user_memory_items WHERE id = ?`, id).Scan(
		&item.ID, &item.CourseID, &item.Category, &item.Content,
		&item.EvidenceCount, &item.Confidence, &item.LastSeenAt, &item.CreatedAt)
	return item, err
}

// Recall fetches the first page of course-specific and global cognitive memories.
func (c *CognitiveStore) Recall(ctx context.Context, courseID string, limit int) ([]MemoryItem, error) {
	items, _, err := c.RecallPage(ctx, courseID, limit, 0)
	return items, err
}

// RecallPage keeps course validation and page selection in the same read snapshot.
func (c *CognitiveStore) RecallPage(ctx context.Context, courseID string, limit, offset int) ([]MemoryItem, int, error) {
	if limit <= 0 || limit > 30 {
		limit = 12
	}
	if offset < 0 || offset > int(^uint(0)>>1)-limit {
		return nil, 0, ErrInvalidInput
	}
	courseID = strings.TrimSpace(courseID)
	tx, err := c.store.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	if err := checkMemoryCourse(ctx, tx, courseID); err != nil {
		return nil, 0, err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT id, course_id, category, content, evidence_count, confidence, last_seen_at, created_at
		FROM user_memory_items
		WHERE course_id = ? OR course_id = ''
		ORDER BY confidence DESC, evidence_count DESC, last_seen_at DESC, id ASC
		LIMIT ? OFFSET ?`, courseID, limit+1, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]MemoryItem, 0)
	for rows.Next() {
		var m MemoryItem
		if err := rows.Scan(&m.ID, &m.CourseID, &m.Category, &m.Content, &m.EvidenceCount, &m.Confidence, &m.LastSeenAt, &m.CreatedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(out) > limit {
		return out[:limit], offset + limit, nil
	}
	return out, 0, nil
}

func (c *CognitiveStore) Delete(ctx context.Context, id string) error {
	return c.store.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM user_memory_items WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func genMemID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
