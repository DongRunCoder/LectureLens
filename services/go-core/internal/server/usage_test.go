package server

import (
	"errors"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUsageQueryValidation(t *testing.T) {
	for _, raw := range []string{"tz_offset_min=841", "offset=-1", "limit=x", "limit=0", "limit=201", "tz_offset_min=-900"} {
		q, _ := url.ParseQuery(raw)
		if _, err := usageFilter(q); err == nil {
			t.Fatal(raw)
		}
	}
	q, _ := url.ParseQuery("provider=p&feature=f&status=ok&course_id=c&limit=12&offset=15&tz_offset_min=-210")
	f, err := usageFilter(q)
	if err != nil {
		t.Fatal(err)
	}
	_, off := time.Now().In(f.Location).Zone()
	if f.Provider != "p" || f.Feature != "f" || f.CourseID != "c" || f.Status != "ok" || f.Limit != 12 || f.Offset != 15 || off != -210*60 {
		t.Fatal(f)
	}
}

func TestSpendGuardAPIAndBatchGates(t *testing.T) {
	ctx := t.Context()
	store, err := db.Open(filepath.Join(t.TempDir(), "limits.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	v := secrets.NewVault()
	v.Set(secrets.ProviderVision, "test-fixture")
	api := New(Dependencies{Store: store, Repo: r, Vault: v, Token: "fixture"})
	send := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer fixture")
		rec := httptest.NewRecorder()
		api.Handler().ServeHTTP(rec, req)
		return rec
	}
	for _, body := range []string{`{}`, `{"monthly_hard_cny":-1}`, `{"daily_hard_cny":10,"monthly_hard_cny":1}`, `{"monthly_hard_cny":1}{}`} {
		if res := send("PUT", "usage/budget", body); res.Code != 400 {
			t.Fatal(res.Code, res.Body)
		}
	}
	res := send("PUT", "usage/budget", `{"monthly_hard_cny":0.001,"custom_rates":[{"model":"demo","provider":"embedding","currency":"CNY","input_cache_miss_per_1m":1000}]}`)
	if res.Code != 200 {
		t.Fatal(res.Code, res.Body)
	}
	ocr := api.captureOCRRequest()
	if _, err := api.reserveOCR(ctx, ocr, repo.Document{}, "job"); !errors.Is(err, repo.ErrMonthlyLimit) {
		t.Fatal("OCR gate", err)
	}
	ocr.finish(nil, nil)
	api.deps.RAG.Embedder().SetCredentialCheck(nil)
	_, err = api.deps.RAG.Embedder().EmbedTexts(llm.WithUsageKind(ctx, "batch"), "fixture", "https://example.invalid", "demo", "c", []string{"doc"})
	if !errors.Is(err, repo.ErrMonthlyLimit) {
		t.Fatal("index gate", err)
	}
	if _, err := r.RecordUsage(ctx, repo.UsageLog{Currency: "CNY", EstimatedCost: .01}); err != nil {
		t.Fatal(err)
	}
	res = send("GET", "system/status", "")
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"spend_guard":`) || !strings.Contains(res.Body.String(), `"pause_reason":"monthly_budget_exceeded"`) {
		t.Fatal(res.Code, res.Body)
	}
}
