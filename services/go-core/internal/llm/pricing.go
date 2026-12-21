package llm

import (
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

const referenceCNYPerUSD = 7.0

// Reference Beijing DashScope and SiliconFlow peak list rates for DeepSeek V4.1 Flash.
// https://help.aliyun.com/zh/model-studio/deepseek-v4-1-flash
// https://www.siliconflow.cn/pricing
var deepSeekFlashChinaPeakRate = ModelRate{
	InputCacheHitPer1M:  0.04 / referenceCNYPerUSD,
	InputCacheMissPer1M: 2 / referenceCNYPerUSD,
	OutputPer1M:         8 / referenceCNYPerUSD,
	Currency:            "USD",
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
	// Reference Alibaba Cloud DashScope Qwen-VL rates (USD equivalent per 1M tokens).
	"qwen-vl-plus": {
		InputCacheHitPer1M:  0.21,
		InputCacheMissPer1M: 0.21,
		OutputPer1M:         0.63,
		Currency:            "USD",
	},
	"qwen-vl-max": {
		InputCacheHitPer1M:  0.42,
		InputCacheMissPer1M: 0.42,
		OutputPer1M:         1.26,
		Currency:            "USD",
	},
	// Reference Cloud Embedding rates (USD per 1M input tokens).
	"text-embedding-v3": {
		InputCacheHitPer1M:  0.07,
		InputCacheMissPer1M: 0.07,
		OutputPer1M:         0,
		Currency:            "USD",
	},
	"text-embedding-v4": {
		InputCacheHitPer1M:  0.07,
		InputCacheMissPer1M: 0.07,
		OutputPer1M:         0,
		Currency:            "USD",
	},
	"text-embedding-3-small": {
		InputCacheHitPer1M:  0.02,
		InputCacheMissPer1M: 0.02,
		OutputPer1M:         0,
		Currency:            "USD",
	},
	"baai/bge-m3": {
		InputCacheHitPer1M:  0.01,
		InputCacheMissPer1M: 0.01,
		OutputPer1M:         0,
		Currency:            "USD",
	},
	"deepseek-ai/deepseek-ocr": {
		InputCacheHitPer1M:  0.10,
		InputCacheMissPer1M: 0.10,
		OutputPer1M:         0.30,
		Currency:            "USD",
	},
}

func EstimateCost(model string, promptTokens, cacheHitTokens, completionTokens int64) (float64, string) {
	key := strings.ToLower(strings.TrimSpace(model))
	rate, ok := defaultRates[key]
	if !ok {
		switch {
		case strings.HasPrefix(key, secrets.DefaultDashScopeChatModel+"-") ||
			strings.HasPrefix(key, strings.ToLower(secrets.DefaultSiliconFlowChatModel)+"-"):
			rate = deepSeekFlashChinaPeakRate
		case strings.Contains(key, "reasoner") || strings.Contains(key, "deepseek-r1"):
			rate = defaultRates["deepseek-reasoner"]
		case strings.Contains(key, "deepseek-ocr"):
			rate = defaultRates["deepseek-ai/deepseek-ocr"]
		case strings.Contains(key, "deepseek"):
			rate = defaultRates["deepseek-chat"]
		case strings.Contains(key, "bge") || strings.Contains(key, "embedding"):
			rate = defaultRates["text-embedding-v3"]
		case strings.Contains(key, "qwen") && strings.Contains(key, "max"):
			rate = defaultRates["qwen-vl-max"]
		case strings.Contains(key, "qwen"):
			rate = defaultRates["qwen-vl-plus"]
		default:
			rate = defaultRates["deepseek-chat"]
		}
	}
	if cacheHitTokens < 0 {
		cacheHitTokens = 0
	}
	if cacheHitTokens > promptTokens {
		cacheHitTokens = promptTokens
	}
	missTokens := promptTokens - cacheHitTokens
	cost := (float64(cacheHitTokens)*rate.InputCacheHitPer1M +
		float64(missTokens)*rate.InputCacheMissPer1M +
		float64(completionTokens)*rate.OutputPer1M) / 1_000_000.0
	return cost, rate.Currency
}
