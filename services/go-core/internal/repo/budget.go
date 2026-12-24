package repo

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
)

const micros = 1_000_000

var (
	ErrMonthlyLimit      = errors.New("monthly_budget_exceeded")
	ErrUnknownRate       = errors.New("unknown_rate")
	ErrBudgetUnavailable = errors.New("budget_unavailable")
)

func SpendPause(err error) string {
	for _, reason := range []error{ErrMonthlyLimit, ErrUnknownRate, ErrBudgetUnavailable} {
		if errors.Is(err, reason) {
			return reason.Error()
		}
	}
	return ""
}

type CustomRate struct {
	Provider string  `json:"provider"`
	Model    string  `json:"model"`
	Currency string  `json:"currency"`
	Hit      float64 `json:"input_cache_hit_per_1m"`
	Miss     float64 `json:"input_cache_miss_per_1m"`
	Output   float64 `json:"output_per_1m"`
}
type BudgetConfig struct {
	MonthlyHardCNY float64      `json:"monthly_hard_cny"`
	MonthlySoftCNY float64      `json:"monthly_soft_cny"`
	DailyHardCNY   float64      `json:"daily_hard_cny"`
	CustomRates    []CustomRate `json:"custom_rates,omitempty"`
}
type SpendGuard struct {
	BudgetConfig
	Month        string  `json:"billing_month"`
	TZOffsetMin  int     `json:"tz_offset_min"`
	FXVersion    string  `json:"fx_version"`
	CNYPerUSD    float64 `json:"cny_per_usd"`
	UsedCNY      float64 `json:"used_cny"`
	ReservedCNY  float64 `json:"reserved_cny"`
	Unresolved   int64   `json:"unresolved"`
	Paused       bool    `json:"paused"`
	PauseReason  string  `json:"pause_reason,omitempty"`
	SoftExceeded bool    `json:"soft_exceeded"`
}

func validMoney(n float64) bool { return n >= 0 && n <= 1e9 && (n == 0 || n >= .000001) }
func (r *Repository) SetBudget(ctx context.Context, cfg BudgetConfig) error {
	if !validMoney(cfg.MonthlyHardCNY) || !validMoney(cfg.MonthlySoftCNY) || cfg.DailyHardCNY != 0 || len(cfg.CustomRates) > 100 {
		return ErrInvalidInput
	}
	seen := map[[2]string]bool{}
	for _, rate := range cfg.CustomRates {
		id := [2]string{rate.Provider, rate.Model}
		if seen[id] || rate.Provider != "custom" && rate.Provider != "embedding" || rate.Currency != "CNY" && rate.Currency != "USD" || strings.TrimSpace(rate.Model) == "" || len(rate.Model) > 200 || !validMoney(rate.Hit) || !validMoney(rate.Miss) || !validMoney(rate.Output) {
			return ErrInvalidInput
		}
		seen[id] = true
	}
	_, seconds := time.Now().Zone()
	return r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		// Freeze this installation's billing offset and reference FX on first
		// configuration. Changing the reporting timezone must never renew a cap.
		_, err := tx.ExecContext(ctx, `INSERT INTO usage_budget(singleton,monthly_limit_micros,soft_limit_micros,timezone,fx_version,cny_per_usd_micros)
 VALUES(1,?,?,?,'reference-v1',?) ON CONFLICT(singleton) DO UPDATE SET monthly_limit_micros=excluded.monthly_limit_micros,soft_limit_micros=excluded.soft_limit_micros`, int64(math.Round(cfg.MonthlyHardCNY*micros)), int64(math.Round(cfg.MonthlySoftCNY*micros)), strconv.Itoa(seconds/60), int64(ReferenceCNYPerUSD*micros))
		if err != nil || cfg.CustomRates == nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM usage_rates"); err != nil {
			return err
		}
		version, err := newUUID()
		if err != nil {
			return err
		}
		for _, rate := range cfg.CustomRates {
			if _, err = tx.ExecContext(ctx, `INSERT INTO usage_rates(provider,model,currency,input_hit,input_miss,output,version) VALUES(?,?,?,?,?,?,?)`, rate.Provider, rate.Model, rate.Currency, rate.Hit, rate.Miss, rate.Output, version); err != nil {
				return err
			}
		}
		return nil
	})
}

type budgetReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readGuard(ctx context.Context, db budgetReader, now time.Time) (SpendGuard, error) {
	_, offset := now.In(time.Local).Zone()
	g := SpendGuard{CNYPerUSD: ReferenceCNYPerUSD, FXVersion: "reference-v1", TZOffsetMin: offset / 60}
	var hard, soft, fx int64
	err := db.QueryRowContext(ctx, `SELECT monthly_limit_micros,soft_limit_micros,timezone,fx_version,cny_per_usd_micros FROM usage_budget WHERE singleton=1`).Scan(&hard, &soft, &g.TZOffsetMin, &g.FXVersion, &fx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return g, err
	}
	if err == nil {
		g.CNYPerUSD = float64(fx) / micros
	}
	g.MonthlyHardCNY = float64(hard) / micros
	g.MonthlySoftCNY = float64(soft) / micros
	loc := time.FixedZone("billing", g.TZOffsetMin*60)
	local := now.In(loc)
	g.Month = local.Format("2006-01")
	start := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, loc)
	rows, err := db.QueryContext(ctx, `SELECT currency,SUM(estimated_cost) FROM api_usage_logs WHERE is_probe=0 AND created_at>=? AND created_at<? GROUP BY currency`, start.UTC().Format(time.RFC3339), start.AddDate(0, 1, 0).UTC().Format(time.RFC3339))
	if err != nil {
		return g, err
	}
	defer rows.Close()
	var amount float64
	for rows.Next() {
		var currency string
		var subtotal float64
		if err := rows.Scan(&currency, &subtotal); err != nil {
			return g, err
		}
		switch currency {
		case "CNY":
			amount += max(0, subtotal)
		case "USD":
			amount += max(0, subtotal) * g.CNYPerUSD
		}
	}
	if err := rows.Err(); err != nil {
		return g, err
	}
	if amount > 1e12 {
		return g, ErrBudgetUnavailable
	}
	used := int64(math.Ceil(amount*micros - 1e-7))
	var reserved int64
	err = db.QueryRowContext(ctx, `SELECT COALESCE(SUM(reserved_micros),0),COUNT(CASE WHEN state='unresolved' THEN 1 END) FROM usage_reservations WHERE billing_month=? AND state IN ('in_flight','reserved','unresolved')`, g.Month).Scan(&reserved, &g.Unresolved)
	if err != nil {
		return g, err
	}
	g.UsedCNY = float64(used) / micros
	g.ReservedCNY = float64(reserved) / micros
	g.SoftExceeded = soft > 0 && used+reserved >= soft
	g.Paused = hard > 0 && used+reserved >= hard
	if g.Paused {
		g.PauseReason = ErrMonthlyLimit.Error()
	}
	return g, nil
}
func (r *Repository) SpendGuard(ctx context.Context) (SpendGuard, error) {
	tx, err := r.store.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return SpendGuard{}, err
	}
	defer tx.Rollback()
	g, err := readGuard(ctx, tx, time.Now())
	if err != nil {
		return g, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT provider,model,currency,input_hit,input_miss,output FROM usage_rates ORDER BY provider,model`)
	if err != nil {
		return g, err
	}
	defer rows.Close()
	for rows.Next() {
		var v CustomRate
		if err := rows.Scan(&v.Provider, &v.Model, &v.Currency, &v.Hit, &v.Miss, &v.Output); err != nil {
			return g, err
		}
		g.CustomRates = append(g.CustomRates, v)
	}
	return g, rows.Err()
}

// Persist before dispatch. Never release ambiguous in-flight attempts on
// restart. RecordUsage settles the matching ID in the ledger transaction.
func (r *Repository) ReserveBatch(ctx context.Context, job, capability string, cny float64, known bool) (string, error) {
	if r == nil {
		return "", nil
	}
	var id string
	err := r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		var limit int64
		err := tx.QueryRowContext(ctx, "SELECT monthly_limit_micros FROM usage_budget WHERE singleton=1").Scan(&limit)
		if errors.Is(err, sql.ErrNoRows) || err == nil && limit == 0 {
			return nil
		}
		if err != nil {
			return err
		}
		if !known || cny < 0 || cny > 1e9 || math.IsNaN(cny) {
			return ErrUnknownRate
		}
		upper := int64(math.Ceil(cny * micros))
		g, err := readGuard(ctx, tx, time.Now())
		if err != nil {
			return err
		}
		if g.Paused || int64(math.Round(g.UsedCNY*micros))+int64(math.Round(g.ReservedCNY*micros))+upper > limit {
			return ErrMonthlyLimit
		}
		id, err = newUUID()
		if err != nil {
			return err
		}
		now := nowRFC3339()
		_, err = tx.ExecContext(ctx, `INSERT INTO usage_reservations(attempt_id,job_id,capability,billing_month,reserved_micros,state,created_at,updated_at) VALUES(?,?,?,?,?,'in_flight',?,?)`, id, job, capability, g.Month, upper, now, now)
		return err
	})
	if err != nil && SpendPause(err) == "" && ctx.Err() == nil {
		return "", ErrBudgetUnavailable
	}
	return id, err
}
func (r *Repository) ReleaseUnsent(ctx context.Context, id string) error {
	if id == "" {
		return nil
	}
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE usage_reservations SET state='released',updated_at=? WHERE attempt_id=? AND state='in_flight'`, nowRFC3339(), id)
		return err
	})
}
func settleUsage(ctx context.Context, tx *sql.Tx, row UsageLog) error {
	state := "settled"
	var actual any = int64(math.Ceil(ToUSD(row.Currency, row.EstimatedCost) * ReferenceCNYPerUSD * micros))
	if row.PriceStatus == "unknown_rate" || row.PriceStatus == "missing_usage" {
		state, actual = "unresolved", nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE usage_reservations SET state=?,actual_micros=?,updated_at=? WHERE attempt_id=? AND state='in_flight'`, state, actual, nowRFC3339(), row.AttemptID)
	return err
}
