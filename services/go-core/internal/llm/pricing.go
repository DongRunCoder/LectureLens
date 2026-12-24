package llm

import (
	"context"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"math"
	"regexp"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

// ModelRate defines estimated pricing per 1,000,000 tokens.
type ModelRate struct {
	InputCacheHitPer1M  float64
	InputCacheMissPer1M float64
	OutputPer1M         float64
	Currency            string
}

// Reference Beijing DashScope and SiliconFlow peak list rates for DeepSeek V4.1 Flash.
// https://help.aliyun.com/zh/model-studio/deepseek-v4-1-flash
// https://www.siliconflow.cn/pricing
var deepSeekFlashChinaPeakRate = ModelRate{
	InputCacheHitPer1M:  0.04,
	InputCacheMissPer1M: 2,
	OutputPer1M:         8,
	Currency:            "CNY",
}

var defaultRates = map[string]ModelRate{
	"deepseek-flash":  {0.006, 0.30, 1.20, "USD"},
	"deepseek-v4-pro": {0.044, 1.32, 3.96, "USD"},
	// Reference public DeepSeek API rates (USD per 1M tokens).
	"deepseek-chat": {
		InputCacheHitPer1M:  0.07,
		InputCacheMissPer1M: 0.27,
		OutputPer1M:         1.10,
		Currency:            "USD",
	},
	"deepseek-reasoner": {
		InputCacheHitPer1M:  0.14,
		InputCacheMissPer1M: 0.55,
		OutputPer1M:         2.19,
		Currency:            "USD",
	},
	secrets.DefaultDashScopeChatModel:                    deepSeekFlashChinaPeakRate,
	strings.ToLower(secrets.DefaultSiliconFlowChatModel): deepSeekFlashChinaPeakRate,
	// https://help.aliyun.com/zh/model-studio/model-pricing (Beijing)
	"text-embedding-v3": {.5, .5, 0, "CNY"},
	"text-embedding-v4": {.5, .5, 0, "CNY"},
	"gte-rerank-v2":     {.8, .8, 0, "CNY"},
	// Standard (non-Pro) models listed at https://www.siliconflow.cn/pricing
	"baai/bge-m3":             {0, 0, 0, "CNY"},
	"baai/bge-reranker-v2-m3": {0, 0, 0, "CNY"},
	// International reference only. https://www.siliconflow.com/models/qwen3-vl-8b-instruct
	"qwen/qwen3-vl-8b-instruct": {.18, .18, .68, "USD"},
	// Legacy USD reference estimates, not verified invoice prices.
	"qwen-vl-plus":             {.21, .21, .63, "USD"},
	"qwen-vl-max":              {.42, .42, 1.26, "USD"},
	"text-embedding-3-small":   {.02, .02, 0, "USD"},
	"deepseek-ai/deepseek-ocr": {.10, .10, .30, "USD"},
}

var datedModel = regexp.MustCompile(`-[0-9]{4}$`)

func tokenRate(model string) (ModelRate, bool) {
	key := strings.ToLower(strings.TrimSpace(model))
	if parent := datedModel.ReplaceAllString(key, ""); parent == secrets.DefaultDashScopeChatModel || parent == strings.ToLower(secrets.DefaultSiliconFlowChatModel) {
		key = parent
	}
	rate, ok := defaultRates[key]
	return rate, ok
}

func EstimateCost(model string, promptTokens, cacheHitTokens, completionTokens int64) (float64, string) {
	rate, ok := tokenRate(model)
	if !ok {
		return 0, ""
	}
	return rate.cost(promptTokens, cacheHitTokens, completionTokens), rate.Currency
}

func (rate ModelRate) cost(promptTokens, cacheHitTokens, completionTokens int64) float64 {
	promptTokens = max(0, promptTokens)
	completionTokens = max(0, completionTokens)
	cacheHitTokens = min(promptTokens, max(0, cacheHitTokens))
	missTokens := promptTokens - cacheHitTokens
	cost := (float64(cacheHitTokens)*rate.InputCacheHitPer1M +
		float64(missTokens)*rate.InputCacheMissPer1M +
		float64(completionTokens)*rate.OutputPer1M) / 1_000_000.0
	return cost
}

func (rate ModelRate) Valid() bool {
	for _, v := range []float64{rate.InputCacheHitPer1M, rate.InputCacheMissPer1M, rate.OutputPer1M} {
		if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return rate.Currency == "USD" || rate.Currency == "CNY"
}

func PriceUsage(row *repo.UsageLog, custom *ModelRate) {
	row.EstimatedCost, row.Currency, row.RateSource, row.RateVersion = 0, "", "", ""
	if row.UsageSource == "local" || row.IsProbe {
		row.PriceStatus = "local"
		if row.IsProbe {
			row.PriceStatus = "probe"
		}
		return
	}
	rate, ok := tokenRate(row.Model)
	if custom != nil && custom.Valid() {
		rate, ok = *custom, true
		row.RateSource = "custom"
	} else if row.Provider == "custom" || row.Provider == "embedding" || custom != nil || !ok {
		row.PriceStatus = "unknown_rate"
		return
	} else {
		row.RateSource = "reference"
	}
	row.RateVersion = "rates-v1"
	row.Currency = rate.Currency
	if row.UsageSource == "missing" && (rate.InputCacheMissPer1M > 0 || rate.InputCacheHitPer1M > 0 || rate.OutputPer1M > 0) {
		row.PriceStatus = "missing_usage"
		return
	}
	row.EstimatedCost = rate.cost(row.PromptTokens, row.CacheHitTokens, row.CompletionTokens)
	row.PriceStatus = "estimated"
}

// Keep existing per-call workflow budgets and traces in USD. The ledger
// stores the unconverted amount for currency-aware reporting.
func UsageUSD(row repo.UsageLog) float64 {
	return repo.ToUSD(row.Currency, row.EstimatedCost)
}

type usageKindKey struct{}

func WithUsageKind(ctx context.Context, kind string) context.Context {
	return context.WithValue(ctx, usageKindKey{}, kind)
}
func UsageKind(ctx context.Context, feature string) string {
	if strings.HasPrefix(feature, "sprint_") {
		return "batch"
	}
	if kind, _ := ctx.Value(usageKindKey{}).(string); kind != "" {
		return kind
	}
	switch feature {
	case "live_translate", "live_catchup", "live_outline_radar":
		return "realtime"
	case "lecture_summary", "ppt_repair", "exam_predict_reasoner", "exam_predict_chat", "vision_ocr":
		return "batch"
	}
	return "interactive"
}

// PriceAttempt is independent of business validation. A malformed response
// can still carry billable tokens.
func PriceAttempt(r *repo.Repository, row *repo.UsageLog) {
	row.IsProbe = row.RequestKind == "probe"
	if r != nil && (row.Provider == "custom" || row.Provider == "embedding") {
		hit, miss, out, cur, version, err := r.UsageRate(context.Background(), row.Provider, row.Model)
		if err == nil {
			PriceUsage(row, &ModelRate{hit, miss, out, cur})
			row.RateVersion = version
			return
		}
	}
	PriceUsage(row, nil)
}

// ReserveAttempt uses serialized bytes as a conservative token bound and
// includes the actual wire output limit. Interactive and local calls bypass
// the monthly gate. A custom endpoint needs an explicit rate under a cap.
func ReserveAttempt(ctx context.Context, r *repo.Repository, row *repo.UsageLog, job string, inputLimit, outputLimit int64) error {
	if r == nil || row.RequestKind != "batch" || row.UsageSource == "local" || row.IsProbe {
		return nil
	}
	rate, known := tokenRate(row.Model)
	if row.Provider == "custom" || row.Provider == "embedding" {
		hit, miss, out, currency, _, err := r.UsageRate(ctx, row.Provider, row.Model)
		rate = ModelRate{hit, miss, out, currency}
		known = err == nil && rate.Valid()
	}
	rate.InputCacheMissPer1M = max(rate.InputCacheMissPer1M, rate.InputCacheHitPer1M)
	upper := rate.cost(inputLimit, 0, outputLimit)
	if rate.Currency == "USD" {
		upper *= repo.ReferenceCNYPerUSD
	}
	id, err := r.ReserveBatch(ctx, job, row.Capability, upper, known)
	row.AttemptID = id
	return err
}
