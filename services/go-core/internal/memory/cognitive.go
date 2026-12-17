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
	ErrInvalidInput = errors.New("invalid memory input")
	ErrNotFound     = errors.New("memory item not found")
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

	var result MemoryItem
	err := c.store.WriteTx(ctx, func(tx *sql.Tx) error {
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
				return err
			}
			result = existing
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		item := MemoryItem{
			ID:            genMemID(),
			CourseID:      strings.TrimSpace(courseID),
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
			return err
		}
		result = item
		return nil
	})
	return result, err
}

// Recall fetches both course-specific and cross-course (course_id = '') cognitive memories.
func (c *CognitiveStore) Recall(ctx context.Context, courseID string, limit int) ([]MemoryItem, error) {
	if limit <= 0 || limit > 30 {
		limit = 12
	}
	rows, err := c.store.DB().QueryContext(ctx, `
		SELECT id, course_id, category, content, evidence_count, confidence, last_seen_at, created_at
		FROM user_memory_items
		WHERE course_id = ? OR course_id = ''
		ORDER BY confidence DESC, evidence_count DESC, last_seen_at DESC
		LIMIT ?`, strings.TrimSpace(courseID), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]MemoryItem, 0)
	for rows.Next() {
		var m MemoryItem
		if err := rows.Scan(&m.ID, &m.CourseID, &m.Category, &m.Content, &m.EvidenceCount, &m.Confidence, &m.LastSeenAt, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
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
