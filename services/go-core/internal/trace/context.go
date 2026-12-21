package trace

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/contexteng"
)

type runKey struct{}

func Bound(ctx context.Context) bool { ar, _ := ctx.Value(runKey{}).(*ActiveRun); return ar != nil }

func (ar *ActiveRun) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, runKey{}, ar)
}

type ProviderRoute struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Success  bool   `json:"success"`
}

type Call struct {
	Feature       string            `json:"feature"`
	Budget        contexteng.Budget `json:"context_budget"`
	CacheHitRatio float64           `json:"cache_hit_ratio"`
	ProviderRoute ProviderRoute     `json:"provider_route"`
	PromptTokens  int64             `json:"prompt_tokens"`
}

func (t *Tracer) Record(ctx context.Context, feature, course string, b contexteng.Budget, route ProviderRoute, prompt, hit int64) {
	ar, _ := ctx.Value(runKey{}).(*ActiveRun)
	if ar != nil && ar.tracer != nil {
		t = ar.tracer
	}
	if t == nil || t.store == nil {
		return
	}
	ratio := 0.0
	if prompt > 0 {
		ratio = float64(max(0, min(hit, prompt))) / float64(prompt)
	}
	data, _ := json.Marshal(b)
	provider, _ := json.Marshal(route)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = t.store.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO agent_traces(run_id,feature,course_id,context_budget_json,cache_hit_ratio,provider_route_json,prompt_tokens)
 VALUES(NULLIF(?,''),?,?,?,?,?,?)`, ar.ID(), feature, course, string(data), ratio, string(provider), prompt)
		return err
	})
}

func (t *Tracer) calls(ctx context.Context, id string) ([]Call, error) {
	rows, err := t.store.DB().QueryContext(ctx, `SELECT feature,context_budget_json,cache_hit_ratio,provider_route_json,prompt_tokens FROM agent_traces WHERE run_id=? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Call{}
	for rows.Next() {
		var c Call
		var b, p []byte
		if err := rows.Scan(&c.Feature, &b, &c.CacheHitRatio, &p, &c.PromptTokens); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &c.Budget); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(p, &c.ProviderRoute); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
