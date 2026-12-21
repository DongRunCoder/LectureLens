package eval

import (
	"context"
	"database/sql"
	"slices"

	"github.com/dongruncoder/lecture-lens/go-core/internal/rsi"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
)

type RegressionError struct{ Comparison EvalComparison }

func (e *RegressionError) Error() string {
	return "候选 Skill 在黄金用例上退化或没有通过任何用例，已阻止晋升。"
}

func (h *Harness) PromotionGate(v *secrets.Vault) rsi.GoldenGate {
	return func(ctx context.Context, a, b skills.Skill) (func(*sql.Tx) error, error) {
		rev := v.ChatRevision()
		comparison, err := h.CompareGolden(ctx, a, b, v)
		if err != nil {
			return nil, err
		}
		var ids []string
		for _, d := range comparison.Changes {
			if d.Regression {
				return nil, &RegressionError{comparison}
			}
			ids = append(ids, d.ID)
		}
		if comparison.RunB.OverallScore == nil || *comparison.RunB.OverallScore == 0 {
			return nil, &RegressionError{comparison}
		}
		return func(tx *sql.Tx) error {
			if rev != v.ChatRevision() {
				return ErrIncomplete
			}
			rows, err := tx.QueryContext(ctx, `SELECT id FROM eval_golden_cases WHERE skill_id=? ORDER BY id`, a.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			var current []string
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					return err
				}
				current = append(current, id)
			}
			if err := rows.Err(); err != nil {
				return err
			}
			if !slices.Equal(current, ids) {
				return rsi.ErrOutdatedCycle
			}
			return nil
		}, nil
	}
}
