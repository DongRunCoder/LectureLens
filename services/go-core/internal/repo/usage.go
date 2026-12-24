package repo

import (
	"context"
	"database/sql"
	"sort"
	"time"
)

type UsageLog struct {
	AttemptID   string `json:"attempt_id"`
	Capability  string `json:"capability"`
	RequestKind string `json:"request_kind"`
	IsProbe     bool   `json:"is_probe"`
	UsageSource string `json:"usage_source"`
	PriceStatus string `json:"price_status"`
	RateSource  string `json:"rate_source"`
	RateVersion string `json:"rate_version"`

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

func (r *Repository) UsageWriteFailures() uint64 { return r.usageFailures.Load() }

const usageColumns = `id, provider, model, feature_tag, course_id, lecture_id,
prompt_tokens, cache_hit_tokens, completion_tokens, reasoning_tokens,
audio_seconds, estimated_cost, currency, latency_ms, status, created_at, COALESCE(attempt_id,''), capability, request_kind, is_probe, usage_source, price_status, rate_source, rate_version`

func scanUsage(row interface{ Scan(...any) error }) (UsageLog, error) {
	var u UsageLog
	err := row.Scan(&u.ID, &u.Provider, &u.Model, &u.FeatureTag, &u.CourseID, &u.LectureID,
		&u.PromptTokens, &u.CacheHitTokens, &u.CompletionTokens, &u.ReasoningTokens,
		&u.AudioSeconds, &u.EstimatedCost, &u.Currency, &u.LatencyMS, &u.Status, &u.CreatedAt, &u.AttemptID, &u.Capability, &u.RequestKind, &u.IsProbe, &u.UsageSource, &u.PriceStatus, &u.RateSource, &u.RateVersion)
	return u, err
}

func (r *Repository) RecordUsage(ctx context.Context, entry UsageLog) (UsageLog, error) {
	if entry.ID == "" {
		id, err := newUUID()
		if err != nil {
			return UsageLog{}, err
		}
		entry.ID = id
	}
	if entry.AttemptID == "" {
		entry.AttemptID = entry.ID
	}
	entry.PromptTokens = max(0, entry.PromptTokens)
	entry.CompletionTokens = max(0, entry.CompletionTokens)
	entry.CacheHitTokens = min(max(0, entry.CacheHitTokens), entry.PromptTokens)
	entry.ReasoningTokens = min(max(0, entry.ReasoningTokens), entry.CompletionTokens)
	if entry.UsageSource == "" {
		entry.UsageSource = "unknown"
	}
	if entry.PriceStatus == "" {
		entry.PriceStatus = "unknown"
	}
	if entry.RequestKind == "" {
		entry.RequestKind = "interactive"
	}
	if entry.IsProbe {
		entry.RequestKind = "probe"
	}
	if entry.Currency == "" && entry.PriceStatus == "unknown" {
		entry.Currency = "USD"
	}
	if entry.Status == "" {
		entry.Status = "ok"
	}
	if entry.CreatedAt == "" {
		entry.CreatedAt = nowRFC3339()
	}
	err := r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `
			INSERT INTO api_usage_logs (
				id, provider, model, feature_tag, course_id, lecture_id,
				prompt_tokens, cache_hit_tokens, completion_tokens, reasoning_tokens,
				audio_seconds, estimated_cost, currency, latency_ms, status, created_at, attempt_id, capability, request_kind, is_probe, usage_source, price_status, rate_source, rate_version
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(attempt_id) WHERE attempt_id IS NOT NULL DO NOTHING`,
			entry.ID, entry.Provider, entry.Model, entry.FeatureTag, entry.CourseID, entry.LectureID,
			entry.PromptTokens, entry.CacheHitTokens, entry.CompletionTokens, entry.ReasoningTokens,
			entry.AudioSeconds, entry.EstimatedCost, entry.Currency, entry.LatencyMS, entry.Status, entry.CreatedAt, entry.AttemptID, entry.Capability, entry.RequestKind, entry.IsProbe, entry.UsageSource, entry.PriceStatus, entry.RateSource, entry.RateVersion)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err == nil && n == 0 {
			entry, err = scanUsage(tx.QueryRowContext(ctx, `SELECT `+usageColumns+` FROM api_usage_logs WHERE attempt_id=?`, entry.AttemptID))
		}
		return err
	})
	if err != nil {
		r.usageFailures.Add(1)
	}
	return entry, err
}

const ReferenceCNYPerUSD = 7.0

func ToUSD(currency string, amount float64) float64 {
	switch currency {
	case "CNY":
		return amount / ReferenceCNYPerUSD
	case "USD":
		return amount
	}
	return 0
}

// Group in the stored currency first. The original API's estimated_cost
// remains a USD equivalent even for providers with mixed historical rates.
func (r *Repository) usageGroups(ctx context.Context, column, since, courseID string) (UsageTotals, []BreakdownItem, error) {
	if column == "" {
		column = "''"
	}
	query := `SELECT ` + column + `,currency,COUNT(*),SUM(prompt_tokens),SUM(cache_hit_tokens),SUM(completion_tokens),SUM(reasoning_tokens),SUM(audio_seconds),SUM(estimated_cost)
 FROM api_usage_logs WHERE 1=1`
	args := []any{}
	if since != "" {
		query += " AND created_at>=?"
		args = append(args, since)
	}
	if courseID != "" {
		query += " AND course_id=?"
		args = append(args, courseID)
	}
	rows, err := r.store.DB().QueryContext(ctx, query+" GROUP BY 1,2", args...)
	if err != nil {
		return UsageTotals{}, nil, err
	}
	defer rows.Close()
	var total UsageTotals
	groups := map[string]*UsageTotals{}
	for rows.Next() {
		var key, currency string
		var v UsageTotals
		if err = rows.Scan(&key, &currency, &v.Requests, &v.PromptTokens, &v.CacheHitTokens, &v.CompletionTokens, &v.ReasoningTokens, &v.AudioSeconds, &v.EstimatedCost); err != nil {
			return UsageTotals{}, nil, err
		}
		if groups[key] == nil {
			groups[key] = new(UsageTotals)
		}
		for _, d := range []*UsageTotals{&total, groups[key]} {
			d.Requests += v.Requests
			d.PromptTokens += v.PromptTokens
			d.CacheHitTokens += v.CacheHitTokens
			d.CompletionTokens += v.CompletionTokens
			d.ReasoningTokens += v.ReasoningTokens
			d.AudioSeconds += v.AudioSeconds
			d.EstimatedCost += ToUSD(currency, v.EstimatedCost)
			if d.PromptTokens > 0 {
				d.CacheHitRate = float64(d.CacheHitTokens) / float64(d.PromptTokens)
			}
		}
	}
	items := make([]BreakdownItem, 0, len(groups))
	for key, v := range groups {
		items = append(items, BreakdownItem{Key: key, Requests: v.Requests, TotalTokens: v.PromptTokens + v.CompletionTokens, CacheHitRate: v.CacheHitRate, EstimatedCost: v.EstimatedCost, Currency: "USD"})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].EstimatedCost == items[j].EstimatedCost {
			return items[i].Key < items[j].Key
		}
		return items[i].EstimatedCost > items[j].EstimatedCost
	})
	return total, items, rows.Err()
}

func (r *Repository) GetUsageSummary(ctx context.Context, courseID string) (UsageSummary, error) {
	now := time.Now().UTC()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)

	today, _, err := r.usageGroups(ctx, "", todayStart, courseID)
	if err != nil {
		return UsageSummary{}, err
	}
	month, _, err := r.usageGroups(ctx, "", monthStart, courseID)
	if err != nil {
		return UsageSummary{}, err
	}
	allTime, _, err := r.usageGroups(ctx, "", "", courseID)
	if err != nil {
		return UsageSummary{}, err
	}
	_, byProvider, err := r.usageGroups(ctx, "provider", "", courseID)
	if err != nil {
		return UsageSummary{}, err
	}
	_, byFeature, err := r.usageGroups(ctx, "feature_tag", "", courseID)
	if err != nil {
		return UsageSummary{}, err
	}

	recentQuery := `SELECT ` + usageColumns + ` FROM api_usage_logs`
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
		u, err := scanUsage(rows)
		if err != nil {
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

// UsageRate reads an explicit per-provider/model override, never a wildcard.
func (r *Repository) UsageRate(ctx context.Context, provider, model string) (hit, miss, output float64, currency, version string, err error) {
	err = r.store.DB().QueryRowContext(ctx, `SELECT input_hit,input_miss,output,currency,version FROM usage_rates WHERE provider=? AND model=?`, provider, model).Scan(&hit, &miss, &output, &currency, &version)
	return
}
