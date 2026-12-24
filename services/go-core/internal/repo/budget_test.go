package repo

import (
	"errors"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestBudgetSerializesAndSurvivesRestart(t *testing.T) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "budget.db")
	store, err := db.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { store.Close() }()
	r := New(store)
	if err = r.SetBudget(ctx, BudgetConfig{MonthlyHardCNY: 10, MonthlySoftCNY: 5}); err != nil {
		t.Fatal(err)
	}
	for currency, amount := range map[string]float64{"USD": 1, "CNY": 1} {
		if _, err = r.RecordUsage(ctx, UsageLog{Currency: currency, EstimatedCost: amount}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	approved := make(chan string, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := r.ReserveBatch(ctx, "job", "ocr", 1.5, true)
			if err == nil {
				approved <- id
			} else if !errors.Is(err, ErrMonthlyLimit) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if len(approved) != 1 {
		t.Fatal(len(approved))
	}
	attempt := <-approved
	store.Close()
	store, err = db.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	r = New(store)
	guard, err := r.SpendGuard(ctx)
	if err != nil || guard.UsedCNY != 8 || guard.ReservedCNY != 1.5 || !guard.SoftExceeded {
		t.Fatal(guard, err)
	}
	if _, err = r.ReserveBatch(ctx, "job", "index", 1, true); !errors.Is(err, ErrMonthlyLimit) {
		t.Fatal("released after restart", err)
	}
	for range 2 {
		_, err = r.RecordUsage(ctx, UsageLog{AttemptID: attempt, EstimatedCost: .4, Currency: "CNY", PriceStatus: "estimated", UsageSource: "provider"})
		if err != nil {
			t.Fatal(err)
		}
	}
	guard, err = r.SpendGuard(ctx)
	if err != nil || guard.UsedCNY != 8.4 || guard.ReservedCNY != 0 {
		t.Fatal(guard, err)
	}
	if _, err = r.ReserveBatch(ctx, "job", "repair", 0, false); !errors.Is(err, ErrUnknownRate) {
		t.Fatal(err)
	}
	id, err := r.ReserveBatch(ctx, "job", "mock", 1.6, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.RecordUsage(ctx, UsageLog{AttemptID: id, PriceStatus: "missing_usage", UsageSource: "missing"}); err != nil {
		t.Fatal(err)
	}
	guard, err = r.SpendGuard(ctx)
	if err != nil || guard.ReservedCNY != 1.6 || !guard.Paused || guard.Unresolved != 1 {
		t.Fatal(guard, err)
	}
	next, err := readGuard(ctx, r.store.DB(), time.Now().AddDate(0, 2, 0))
	if err != nil || next.Paused || next.UsedCNY != 0 || next.ReservedCNY != 0 {
		t.Fatal(next, err)
	}
}
