package repo

import "testing"

func TestUsageAttemptIdempotent(t *testing.T) {
	r := openTestRepo(t)
	ctx := t.Context()
	row := UsageLog{AttemptID: "once", Provider: "p", Model: "x", FeatureTag: "chat", Capability: "chat", Currency: "CNY", PromptTokens: 5, CacheHitTokens: 12, RateVersion: "test", PriceStatus: "estimated", UsageSource: "provider", EstimatedCost: 2}
	first, err := r.RecordUsage(ctx, row)
	if err != nil {
		t.Fatal(err)
	}
	row.EstimatedCost = 8
	second, err := r.RecordUsage(ctx, row)
	if err != nil || second.ID != first.ID || second.EstimatedCost != 2 {
		t.Fatal(second, err)
	}
	row.AttemptID = "retry"
	if _, err = r.RecordUsage(ctx, row); err != nil {
		t.Fatal(err)
	}
	sum, err := r.GetUsageSummary(ctx, "")
	if err != nil || len(sum.Recent) != 2 || sum.AllTime.CacheHitTokens != 10 || sum.Recent[0].RateVersion != "test" || sum.Recent[0].AttemptID == "" {
		t.Fatal(sum, err)
	}
	if _, err = r.store.DB().Exec("DROP TABLE api_usage_logs"); err != nil {
		t.Fatal(err)
	}
	if _, err = r.RecordUsage(ctx, UsageLog{}); err == nil || r.UsageWriteFailures() != 1 {
		t.Fatal("lost accounting failure", err)
	}
}

func TestOriginalCurrencyAndLegacyTotal(t *testing.T) {
	r := openTestRepo(t)
	for currency, cost := range map[string]float64{"USD": 2, "CNY": 7} {
		if _, err := r.RecordUsage(t.Context(), UsageLog{Provider: "p", Currency: currency, EstimatedCost: cost}); err != nil {
			t.Fatal(err)
		}
	}
	sum, err := r.GetUsageSummary(t.Context(), "")
	if err != nil || sum.AllTime.EstimatedCost != 3 || len(sum.ByProvider) != 1 || sum.ByProvider[0].EstimatedCost != 3 || sum.ByProvider[0].Currency != "USD" {
		t.Fatal(sum, err)
	}
}
