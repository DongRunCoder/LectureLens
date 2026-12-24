package llm

import (
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"math"
	"testing"
)

func TestNativeAndUnknownRate(t *testing.T) {
	for _, name := range []string{"unlisted", "custom-deepseek", "qwen-unknown", "embedding-test"} {
		if n, cur := EstimateCost(name, 1000, 500, 400); n != 0 || cur != "" {
			t.Errorf("%s charged %v %s", name, n, cur)
		}
	}
	row := repo.UsageLog{Provider: "qwen", Model: "deepseek-v4.1-flash-1017", UsageSource: "provider", PromptTokens: 2000, CacheHitTokens: 1000, CompletionTokens: 1000}
	PriceUsage(&row, nil)
	if row.Currency != "CNY" || math.Abs(row.EstimatedCost-.01004) > 1e-10 || row.PriceStatus != "estimated" {
		t.Fatal(row)
	}
	row.Provider = "custom"
	PriceUsage(&row, nil)
	if row.PriceStatus != "unknown_rate" || row.EstimatedCost != 0 {
		t.Fatal(row)
	}
	rate := ModelRate{1, 2, 3, "USD"}
	PriceUsage(&row, &rate)
	if row.Currency != "USD" || row.EstimatedCost != .006 || row.RateSource != "custom" {
		t.Fatal(row)
	}
	row.UsageSource = "missing"
	PriceUsage(&row, &rate)
	if row.PriceStatus != "missing_usage" || row.EstimatedCost != 0 {
		t.Fatal(row)
	}
	row.UsageSource = "local"
	PriceUsage(&row, nil)
	if row.PriceStatus != "local" || row.EstimatedCost != 0 {
		t.Fatal(row)
	}
}
