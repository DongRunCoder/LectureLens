package repo

import (
	"fmt"
	"testing"
	"time"
)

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

func TestUsageLocalCalendarFilterAndCache(t *testing.T) {
	r := openTestRepo(t)
	noon := time.Date(2026, 3, 1, 2, 0, 0, 0, time.UTC)
	for i, created := range []string{"2026-02-28T15:59:59Z", "2026-02-28T16:00:00Z", "2026-03-01T00:00:00Z", "2026-03-01T00:01:00Z", "2026-03-01T00:02:00Z", "2026-03-01T00:03:00Z"} {
		row := UsageLog{CreatedAt: created, CourseID: "c", Provider: "p", Capability: "chat", Model: "x", Status: "ok", FeatureTag: "qa", Currency: "USD", EstimatedCost: 1, PromptTokens: 100, CacheHitTokens: 50}
		switch i {
		case 1:
			row.Currency = "CNY"
			row.EstimatedCost = 7
			row.PromptTokens = 300
			row.CacheHitTokens = 100
		case 2:
			row.Capability = "embedding"
			row.AudioSeconds = 3
		case 3:
			row.Status = "failed"
		case 4:
			row.IsProbe = true
		case 5:
			row.UsageSource = "local"
			row.EstimatedCost = 0
		}
		if _, err := r.RecordUsage(t.Context(), row); err != nil {
			t.Fatal(err)
		}
	}
	f := UsageFilter{Location: time.FixedZone("east", 8*3600)}
	sum, err := r.usageSummary(t.Context(), f, noon)
	if err != nil || sum.Today.Requests != 4 || sum.Month.Requests != 4 || sum.Total != 5 || sum.AllTime.LLMCacheHitRate != .375 || sum.AllTime.CacheHitRate != 300.0/700 || sum.AllTime.EstimatedCostCNY != 28 || sum.CurrencyTotals["USD"] != 3 || sum.ByProvider[0].AudioSeconds != 3 || sum.ByProvider[0].LLMCacheHitRate != .375 {
		t.Fatal(sum, err)
	}
	f.Location = time.FixedZone("west", -5*3600)
	sum, err = r.usageSummary(t.Context(), f, noon.Add(4*time.Hour))
	if err != nil || sum.Today.Requests != 0 || sum.Month.Requests != 0 || sum.Month.LLMCacheHitRate != 0 {
		t.Fatal(sum, err)
	}
	for i := range 56 {
		_, err = r.RecordUsage(t.Context(), UsageLog{ID: fmt.Sprintf("same%02d", i), CourseID: "c", CreatedAt: "2026-02-28T23:00:00Z", Provider: "p", FeatureTag: "page", Status: "failed"})
		if err != nil {
			t.Fatal(err)
		}
	}
	f = UsageFilter{CourseID: "c", Provider: "p", Feature: "page", Status: "failed"}
	sum, err = r.usageSummary(t.Context(), f, noon)
	if err != nil || sum.Total != 56 || len(sum.Recent) != 50 || sum.Recent[49].ID != "same06" || len(sum.ByFeature) != 1 {
		t.Fatal(sum, err)
	}
	f.Offset = 50
	sum, err = r.usageSummary(t.Context(), f, noon)
	if err != nil || len(sum.Recent) != 6 || sum.Recent[0].ID != "same05" || sum.AllTime.Requests != 56 {
		t.Fatal(sum, err)
	}
}
