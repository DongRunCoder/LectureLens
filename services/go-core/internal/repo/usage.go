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

type CurrencySummary struct {
	CurrencyTotals   map[string]float64 `json:"currency_totals"`
	EstimatedCostCNY float64            `json:"estimated_cost_cny"`
	EstimatedCostUSD float64            `json:"estimated_cost_usd"`
	LLMCacheHitRate  float64            `json:"llm_cache_hit_rate"`
	UnpricedRequests int64              `json:"unpriced_requests"`
}
type UsageTotals struct {
	CurrencySummary
	llmPrompt, llmHit int64
	Requests          int64   `json:"requests"`
	PromptTokens      int64   `json:"prompt_tokens"`
	CacheHitTokens    int64   `json:"cache_hit_tokens"`
	CompletionTokens  int64   `json:"completion_tokens"`
	ReasoningTokens   int64   `json:"reasoning_tokens"`
	AudioSeconds      float64 `json:"audio_seconds"`
	EstimatedCost     float64 `json:"estimated_cost"`
	CacheHitRate      float64 `json:"cache_hit_rate"`
}

type BreakdownItem struct {
	CurrencySummary
	AudioSeconds  float64 `json:"audio_seconds"`
	Key           string  `json:"key"`
	Requests      int64   `json:"requests"`
	TotalTokens   int64   `json:"total_tokens"`
	CacheHitRate  float64 `json:"cache_hit_rate"`
	EstimatedCost float64 `json:"estimated_cost"`
	Currency      string  `json:"currency"`
}

type UsageSummary struct {
	CurrencySummary
	Total         int64           `json:"total"`
	Limit         int             `json:"limit"`
	Offset        int             `json:"offset"`
	WriteFailures uint64          `json:"write_failures"`
	CNYPerUSD     float64         `json:"cny_per_usd"`
	Today         UsageTotals     `json:"today"`
	Month         UsageTotals     `json:"month"`
	AllTime       UsageTotals     `json:"all_time"`
	ByProvider    []BreakdownItem `json:"by_provider"`
	ByFeature     []BreakdownItem `json:"by_feature"`
	Recent        []UsageLog      `json:"recent"`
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
	reserved := entry.AttemptID != ""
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
		if err == nil && reserved {
			return settleUsage(ctx, tx, entry)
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

type UsageFilter struct {
	CourseID, Provider, Feature, Status string
	Limit, Offset                       int
	Location                            *time.Location
}

func (f UsageFilter) where() (string, []any) {
	clause := " WHERE is_probe=0"
	args := []any{}
	for _, pair := range [][2]string{{"course_id", f.CourseID}, {"provider", f.Provider}, {"feature_tag", f.Feature}, {"status", f.Status}} {
		if pair[1] != "" {
			clause += " AND " + pair[0] + "=?"
			args = append(args, pair[1])
		}
	}
	return clause, args
}
func newTotals() UsageTotals {
	return UsageTotals{CurrencySummary: CurrencySummary{CurrencyTotals: map[string]float64{}}}
}
func (d *UsageTotals) add(v UsageTotals, currency string) {
	d.Requests += v.Requests
	d.PromptTokens += v.PromptTokens
	d.CacheHitTokens += v.CacheHitTokens
	d.CompletionTokens += v.CompletionTokens
	d.ReasoningTokens += v.ReasoningTokens
	d.AudioSeconds += v.AudioSeconds
	d.UnpricedRequests += v.UnpricedRequests
	if currency != "" {
		d.CurrencyTotals[currency] += v.EstimatedCost
	}
	d.EstimatedCostUSD += ToUSD(currency, v.EstimatedCost)
	d.EstimatedCost = d.EstimatedCostUSD
	d.EstimatedCostCNY = d.EstimatedCostUSD * ReferenceCNYPerUSD
	d.llmPrompt += v.llmPrompt
	d.llmHit += v.llmHit
	if d.llmPrompt > 0 {
		d.LLMCacheHitRate = float64(d.llmHit) / float64(d.llmPrompt)
	}
	// Preserve the aggregate ratio for v0.2.4. New clients use the
	// separately scoped llm_cache_hit_rate, including when it is zero.
	if d.PromptTokens > 0 {
		d.CacheHitRate = float64(d.CacheHitTokens) / float64(d.PromptTokens)
	}
}

type usageDimension map[string]UsageTotals

func (d usageDimension) add(key string, v UsageTotals, currency string) {
	total, ok := d[key]
	if !ok {
		total = newTotals()
	}
	total.add(v, currency)
	d[key] = total
}
func (d usageDimension) items() []BreakdownItem {
	items := make([]BreakdownItem, 0, len(d))
	for key, v := range d {
		items = append(items, BreakdownItem{CurrencySummary: v.CurrencySummary, AudioSeconds: v.AudioSeconds, Key: key, Requests: v.Requests, TotalTokens: v.PromptTokens + v.CompletionTokens, CacheHitRate: v.CacheHitRate, EstimatedCost: v.EstimatedCost, Currency: "USD"})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].EstimatedCost == items[j].EstimatedCost {
			return items[i].Key < items[j].Key
		}
		return items[i].EstimatedCost > items[j].EstimatedCost
	})
	return items
}
func (r *Repository) GetUsageSummary(ctx context.Context, courseID string) (UsageSummary, error) {
	return r.FilterUsage(ctx, UsageFilter{CourseID: courseID})
}
func (r *Repository) FilterUsage(ctx context.Context, f UsageFilter) (UsageSummary, error) {
	return r.usageSummary(ctx, f, time.Now())
}

// Use one read snapshot and one set of predicates for every dimension and
// the detail page. Historical rows without a known capability cannot safely
// contribute to the chat-only cache metric.
func (r *Repository) usageSummary(ctx context.Context, f UsageFilter, now time.Time) (UsageSummary, error) {
	if f.Limit == 0 {
		f.Limit = 50
	}
	if f.Offset < 0 || f.Limit < 1 || f.Limit > 200 {
		return UsageSummary{}, ErrInvalidInput
	}
	if f.Location == nil {
		f.Location = time.Local
	}
	local := now.In(f.Location)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, f.Location)
	month := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, f.Location)
	utc := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
	where, args := f.where()
	const cloudChat = `status='ok' AND usage_source!='local' AND provider NOT IN ('ollama','lmstudio','local_llm') AND capability IN ('chat','reasoning','live_translate')`
	query := `SELECT provider,feature_tag,currency,created_at>=? AND created_at<?,created_at>=? AND created_at<?,
 COUNT(*),SUM(prompt_tokens),SUM(cache_hit_tokens),SUM(completion_tokens),SUM(reasoning_tokens),
 SUM(audio_seconds),SUM(estimated_cost),
 SUM(CASE WHEN ` + cloudChat + ` THEN prompt_tokens ELSE 0 END),
 SUM(CASE WHEN ` + cloudChat + ` THEN MIN(prompt_tokens,MAX(0,cache_hit_tokens)) ELSE 0 END),
 SUM(CASE WHEN price_status IN ('missing_usage','unknown_rate') OR currency NOT IN ('CNY','USD','') THEN 1 ELSE 0 END)
 FROM api_usage_logs` + where + ` GROUP BY 1,2,3,4,5`
	tx, err := r.store.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return UsageSummary{}, err
	}
	defer tx.Rollback()
	dates := []any{utc(day), utc(day.AddDate(0, 0, 1)), utc(month), utc(month.AddDate(0, 1, 0))}
	rows, err := tx.QueryContext(ctx, query, append(dates, args...)...)
	if err != nil {
		return UsageSummary{}, err
	}
	defer rows.Close()
	providers, features := usageDimension{}, usageDimension{}
	sum := UsageSummary{Limit: f.Limit, Offset: f.Offset, Today: newTotals(), Month: newTotals(), AllTime: newTotals(), CNYPerUSD: ReferenceCNYPerUSD, Recent: []UsageLog{}, WriteFailures: r.UsageWriteFailures()}
	for rows.Next() {
		var v UsageTotals
		var provider, feature, currency string
		var isToday, isMonth bool
		if err = rows.Scan(&provider, &feature, &currency, &isToday, &isMonth, &v.Requests, &v.PromptTokens, &v.CacheHitTokens, &v.CompletionTokens, &v.ReasoningTokens, &v.AudioSeconds, &v.EstimatedCost, &v.llmPrompt, &v.llmHit, &v.UnpricedRequests); err != nil {
			return UsageSummary{}, err
		}
		sum.AllTime.add(v, currency)
		if isToday {
			sum.Today.add(v, currency)
		}
		if isMonth {
			sum.Month.add(v, currency)
		}
		providers.add(provider, v, currency)
		features.add(feature, v, currency)
	}
	if err := rows.Err(); err != nil {
		return UsageSummary{}, err
	}
	sum.Total = sum.AllTime.Requests
	sum.CurrencySummary = sum.AllTime.CurrencySummary
	sum.ByProvider, sum.ByFeature = providers.items(), features.items()
	recent, err := tx.QueryContext(ctx, `SELECT `+usageColumns+` FROM api_usage_logs`+where+` ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?`, append(args, f.Limit, f.Offset)...)
	if err != nil {
		return UsageSummary{}, err
	}
	defer recent.Close()
	for recent.Next() {
		row, err := scanUsage(recent)
		if err != nil {
			return UsageSummary{}, err
		}
		sum.Recent = append(sum.Recent, row)
	}
	return sum, recent.Err()
}

// UsageRate reads an explicit per-provider/model override, never a wildcard.
func (r *Repository) UsageRate(ctx context.Context, provider, model string) (hit, miss, output float64, currency, version string, err error) {
	err = r.store.DB().QueryRowContext(ctx, `SELECT input_hit,input_miss,output,currency,version FROM usage_rates WHERE provider=? AND model=?`, provider, model).Scan(&hit, &miss, &output, &currency, &version)
	return
}
