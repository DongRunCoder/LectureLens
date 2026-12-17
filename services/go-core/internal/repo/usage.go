package repo

import (
	"context"
	"database/sql"
	"time"
)

type UsageLog struct {
	ID               string  `json:"id"`
	Provider         string  `json:"provider"`
	Model            string  `json:"model"`
	FeatureTag       string  `json:"feature_tag"`
	CourseID         string  `json:"course_id,omitempty"`
	LectureID        string  `json:"lecture_id,omitempty"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CacheHitTokens   int64   `json:"cache_hit_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	ReasoningTokens  int64   `json:"reasoning_tokens"`
	AudioSeconds     float64 `json:"audio_seconds"`
	EstimatedCost    float64 `json:"estimated_cost"`
	Currency         string  `json:"currency"`
	LatencyMS        int64   `json:"latency_ms"`
	Status           string  `json:"status"`
	CreatedAt        string  `json:"created_at"`
}

type UsageTotals struct {
	Requests         int64   `json:"requests"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CacheHitTokens   int64   `json:"cache_hit_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	ReasoningTokens  int64   `json:"reasoning_tokens"`
	AudioSeconds     float64 `json:"audio_seconds"`
	EstimatedCost    float64 `json:"estimated_cost"`
	CacheHitRate     float64 `json:"cache_hit_rate"`
}

type BreakdownItem struct {
	Key           string  `json:"key"`
	Requests      int64   `json:"requests"`
	TotalTokens   int64   `json:"total_tokens"`
	CacheHitRate  float64 `json:"cache_hit_rate"`
	EstimatedCost float64 `json:"estimated_cost"`
	Currency      string  `json:"currency"`
}

type UsageSummary struct {
	Today      UsageTotals     `json:"today"`
	Month      UsageTotals     `json:"month"`
	AllTime    UsageTotals     `json:"all_time"`
	ByProvider []BreakdownItem `json:"by_provider"`
	ByFeature  []BreakdownItem `json:"by_feature"`
	Recent     []UsageLog      `json:"recent"`
}

func (r *Repository) RecordUsage(ctx context.Context, entry UsageLog) (UsageLog, error) {
	if entry.ID == "" {
		id, err := newUUID()
		if err != nil {
			return UsageLog{}, err
		}
		entry.ID = id
	}
	if entry.Currency == "" {
		entry.Currency = "USD"
	}
	if entry.Status == "" {
		entry.Status = "ok"
	}
	if entry.CreatedAt == "" {
		entry.CreatedAt = nowRFC3339()
	}
	err := r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO api_usage_logs (
				id, provider, model, feature_tag, course_id, lecture_id,
				prompt_tokens, cache_hit_tokens, completion_tokens, reasoning_tokens,
				audio_seconds, estimated_cost, currency, latency_ms, status, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			entry.ID, entry.Provider, entry.Model, entry.FeatureTag, entry.CourseID, entry.LectureID,
			entry.PromptTokens, entry.CacheHitTokens, entry.CompletionTokens, entry.ReasoningTokens,
			entry.AudioSeconds, entry.EstimatedCost, entry.Currency, entry.LatencyMS, entry.Status, entry.CreatedAt)
		return err
	})
	return entry, err
}

func (r *Repository) queryTotals(ctx context.Context, since string, courseID string) (UsageTotals, error) {
	query := `
		SELECT COUNT(*),
		       COALESCE(SUM(prompt_tokens), 0),
		       COALESCE(SUM(cache_hit_tokens), 0),
		       COALESCE(SUM(completion_tokens), 0),
		       COALESCE(SUM(reasoning_tokens), 0),
		       COALESCE(SUM(audio_seconds), 0),
		       COALESCE(SUM(estimated_cost), 0)
		FROM api_usage_logs
		WHERE 1=1`
	args := make([]any, 0, 2)
	if since != "" {
		query += ` AND created_at >= ?`
		args = append(args, since)
	}
	if courseID != "" {
		query += ` AND course_id = ?`
		args = append(args, courseID)
	}
	var t UsageTotals
	if err := r.store.DB().QueryRowContext(ctx, query, args...).Scan(
		&t.Requests, &t.PromptTokens, &t.CacheHitTokens, &t.CompletionTokens,
		&t.ReasoningTokens, &t.AudioSeconds, &t.EstimatedCost,
	); err != nil {
		return UsageTotals{}, err
	}
	if t.PromptTokens > 0 {
		t.CacheHitRate = float64(t.CacheHitTokens) / float64(t.PromptTokens)
	}
	return t, nil
}

func (r *Repository) queryBreakdown(ctx context.Context, column, courseID string) ([]BreakdownItem, error) {
	query := `
		SELECT ` + column + `,
		       COUNT(*),
		       COALESCE(SUM(prompt_tokens + completion_tokens), 0),
		       COALESCE(SUM(prompt_tokens), 0),
		       COALESCE(SUM(cache_hit_tokens), 0),
		       COALESCE(SUM(estimated_cost), 0),
		       COALESCE(MAX(currency), 'USD')
		FROM api_usage_logs`
	args := make([]any, 0, 1)
	if courseID != "" {
		query += ` WHERE course_id = ?`
		args = append(args, courseID)
	}
	query += ` GROUP BY ` + column + ` ORDER BY SUM(estimated_cost) DESC, COUNT(*) DESC`

	rows, err := r.store.DB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BreakdownItem, 0)
	for rows.Next() {
		var item BreakdownItem
		var promptSum, cacheSum int64
		if err := rows.Scan(&item.Key, &item.Requests, &item.TotalTokens, &promptSum, &cacheSum, &item.EstimatedCost, &item.Currency); err != nil {
			return nil, err
		}
		if promptSum > 0 {
			item.CacheHitRate = float64(cacheSum) / float64(promptSum)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *Repository) GetUsageSummary(ctx context.Context, courseID string) (UsageSummary, error) {
	now := time.Now().UTC()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)

	today, err := r.queryTotals(ctx, todayStart, courseID)
	if err != nil {
		return UsageSummary{}, err
	}
	month, err := r.queryTotals(ctx, monthStart, courseID)
	if err != nil {
		return UsageSummary{}, err
	}
	allTime, err := r.queryTotals(ctx, "", courseID)
	if err != nil {
		return UsageSummary{}, err
	}
	byProvider, err := r.queryBreakdown(ctx, "provider", courseID)
	if err != nil {
		return UsageSummary{}, err
	}
	byFeature, err := r.queryBreakdown(ctx, "feature_tag", courseID)
	if err != nil {
		return UsageSummary{}, err
	}

	recentQuery := `
		SELECT id, provider, model, feature_tag, course_id, lecture_id,
		       prompt_tokens, cache_hit_tokens, completion_tokens, reasoning_tokens,
		       audio_seconds, estimated_cost, currency, latency_ms, status, created_at
		FROM api_usage_logs`
	args := make([]any, 0, 1)
	if courseID != "" {
		recentQuery += ` WHERE course_id = ?`
		args = append(args, courseID)
	}
	recentQuery += ` ORDER BY created_at DESC LIMIT 20`

	rows, err := r.store.DB().QueryContext(ctx, recentQuery, args...)
	if err != nil {
		return UsageSummary{}, err
	}
	defer rows.Close()
	recent := make([]UsageLog, 0)
	for rows.Next() {
		var u UsageLog
		if err := rows.Scan(&u.ID, &u.Provider, &u.Model, &u.FeatureTag, &u.CourseID, &u.LectureID,
			&u.PromptTokens, &u.CacheHitTokens, &u.CompletionTokens, &u.ReasoningTokens,
			&u.AudioSeconds, &u.EstimatedCost, &u.Currency, &u.LatencyMS, &u.Status, &u.CreatedAt); err != nil {
			return UsageSummary{}, err
		}
		recent = append(recent, u)
	}
	if err := rows.Err(); err != nil {
		return UsageSummary{}, err
	}
	return UsageSummary{
		Today: today, Month: month, AllTime: allTime,
		ByProvider: byProvider, ByFeature: byFeature, Recent: recent,
	}, nil
}
