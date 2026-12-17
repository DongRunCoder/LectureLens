package rsi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
)

func (e *Engine) saveCycle(ctx context.Context, c Cycle) error {
	return e.store.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO rsi_cycles
			(id, target_type, target_id, mode, max_generations, generations_run, baseline_score, best_score, status, summary_zh, cost_usd, budget_cap_usd, trace_run_id, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			c.ID, c.TargetType, c.TargetID, c.Mode, c.MaxGenerations, c.GenerationsRun,
			c.BaselineScore, c.BestScore, c.Status, c.SummaryZh, c.CostUSD, c.BudgetCapUSD,
			c.TraceRunID, c.CreatedAt, c.UpdatedAt); err != nil {
			return err
		}
		for _, cand := range c.Candidates {
			safeFlag := 0
			if cand.SafetyPassed {
				safeFlag = 1
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO rsi_candidates
				(id, cycle_id, generation, hypothesis_zh, patch_diff, candidate_payload_json, eval_run_id, score_before, score_after, safety_passed, decision, decision_reason, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				cand.ID, c.ID, cand.Generation, cand.HypothesisZh, cand.PatchDiff, cand.CandidatePayload,
				cand.EvalRunID, cand.ScoreBefore, cand.ScoreAfter, safeFlag, cand.Decision, cand.DecisionReason, cand.CreatedAt); err != nil {
				return err
			}
		}
		return nil
	})
}

func (e *Engine) PromoteCycle(ctx context.Context, cycleID string) (Cycle, LearnedRule, error) {
	c, err := e.GetCycle(ctx, cycleID)
	if err != nil {
		return Cycle{}, LearnedRule{}, err
	}
	if c.Status != "pending_approval" {
		return Cycle{}, LearnedRule{}, fmt.Errorf("%w: cycle status is %s", ErrInvalidState, c.Status)
	}
	var best *Candidate
	for i := range c.Candidates {
		if c.Candidates[i].Decision == "accepted" && c.Candidates[i].SafetyPassed {
			if best == nil || c.Candidates[i].ScoreAfter >= best.ScoreAfter {
				best = &c.Candidates[i]
			}
		}
	}
	if best == nil {
		return Cycle{}, LearnedRule{}, fmt.Errorf("%w: no accepted safe candidate", ErrInvalidState)
	}

	prevPayload := e.loadBaselinePayload(c.TargetType, c.TargetID)
	ruleType := "skill_version"
	title := fmt.Sprintf("Skill %s 自动优化", c.TargetID)

	switch c.TargetType {
	case "skill":
		if e.skills != nil {
			var updated skills.Skill
			if err := json.Unmarshal([]byte(best.CandidatePayload), &updated); err != nil {
				return Cycle{}, LearnedRule{}, err
			}
			orig := e.skills.Resolve(c.TargetID)
			if updated.ID == "" {
				updated.ID = orig.ID
			}
			if updated.Name == "" {
				updated.Name = orig.Name
			}
			updated.Version = bumpMinorVersion(orig.Version)
			if _, err := e.skills.SaveCustom(updated); err != nil {
				return Cycle{}, LearnedRule{}, err
			}
			title = fmt.Sprintf("%s (v%s)", updated.Name, updated.Version)
		}
	case "bilingual_rule":
		ruleType = "bilingual_alias"
		var p struct {
			TermZh string `json:"term_zh"`
			TermEn string `json:"term_en"`
		}
		_ = json.Unmarshal([]byte(best.CandidatePayload), &p)
		title = fmt.Sprintf("跨语言规则: %s → %s", p.TermZh, p.TermEn)
	case "codeact_macro":
		ruleType = "codeact_macro"
		var p struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal([]byte(best.CandidatePayload), &p)
		title = fmt.Sprintf("CodeAct 验算宏: %s", p.Name)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	rule := LearnedRule{
		ID:                genRSIID(),
		RuleType:          ruleType,
		ScopeKey:          c.TargetID,
		Version:           c.GenerationsRun,
		Active:            true,
		Title:             title,
		PayloadJSON:       best.CandidatePayload,
		PreviousPayload:   prevPayload,
		SourceCycleID:     c.ID,
		SourceCandidateID: best.ID,
		CreatedAt:         now,
	}

	err = e.store.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO rsi_learned_rules
			(id, rule_type, scope_key, version, active, title, payload_json, previous_payload_json, source_cycle_id, source_candidate_id, created_at)
			VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?)`,
			rule.ID, rule.RuleType, rule.ScopeKey, rule.Version, rule.Title,
			rule.PayloadJSON, rule.PreviousPayload, rule.SourceCycleID, rule.SourceCandidateID, rule.CreatedAt); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE rsi_cycles SET status = 'promoted', updated_at = ? WHERE id = ?`, now, c.ID)
		return err
	})
	if err != nil {
		return Cycle{}, LearnedRule{}, err
	}
	c.Status = "promoted"
	c.UpdatedAt = now
	return c, rule, nil
}

func (e *Engine) RollbackCycle(ctx context.Context, cycleID string) (Cycle, error) {
	c, err := e.GetCycle(ctx, cycleID)
	if err != nil {
		return Cycle{}, err
	}
	if c.Status != "promoted" {
		return Cycle{}, fmt.Errorf("%w: only promoted cycle can be rolled back", ErrInvalidState)
	}

	// Restore previous Skill snapshot if this cycle mutated a SKILL.md.
	var prevJSON, ruleType, scopeKey string
	err = e.store.DB().QueryRowContext(ctx, `
		SELECT rule_type, scope_key, previous_payload_json
		FROM rsi_learned_rules WHERE source_cycle_id = ? AND active = 1
		ORDER BY created_at DESC LIMIT 1`, cycleID).Scan(&ruleType, &scopeKey, &prevJSON)
	if err == nil && ruleType == "skill_version" && e.skills != nil {
		// Try deleting custom override first if builtin exists; otherwise restore previous custom skill.
		if delErr := e.skills.DeleteCustom(scopeKey); delErr != nil && prevJSON != "" {
			var prevSk skills.Skill
			if json.Unmarshal([]byte(prevJSON), &prevSk) == nil && prevSk.ID != "" {
				_, _ = e.skills.SaveCustom(prevSk)
			}
		} else if prevJSON != "" {
			// If previous skill wasn't builtin (no longer exists after delete), restore it cleanly.
			if _, ok := e.skills.Get(scopeKey); !ok {
				var prevSk skills.Skill
				if json.Unmarshal([]byte(prevJSON), &prevSk) == nil && prevSk.ID != "" {
					_, _ = e.skills.SaveCustom(prevSk)
				}
			}
		}
	}

	now := time.Now().UTC().Format(time.RFC3339)
	err = e.store.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE rsi_learned_rules SET active = 0 WHERE source_cycle_id = ?`, cycleID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE rsi_cycles SET status = 'rolled_back', updated_at = ? WHERE id = ?`, now, cycleID)
		return err
	})
	if err != nil {
		return Cycle{}, err
	}
	c.Status = "rolled_back"
	c.UpdatedAt = now
	return c, nil
}

func (e *Engine) ListCycles(ctx context.Context, limit int) ([]Cycle, error) {
	if limit <= 0 || limit > 40 {
		limit = 20
	}
	rows, err := e.store.DB().QueryContext(ctx, `
		SELECT id, target_type, target_id, mode, max_generations, generations_run,
		       baseline_score, best_score, status, summary_zh, cost_usd, budget_cap_usd, trace_run_id, created_at, updated_at
		FROM rsi_cycles ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Cycle, 0)
	for rows.Next() {
		var c Cycle
		if err := rows.Scan(
			&c.ID, &c.TargetType, &c.TargetID, &c.Mode, &c.MaxGenerations, &c.GenerationsRun,
			&c.BaselineScore, &c.BestScore, &c.Status, &c.SummaryZh, &c.CostUSD, &c.BudgetCapUSD,
			&c.TraceRunID, &c.CreatedAt, &c.UpdatedAt,
		); err != nil {
			return nil, err
		}
		c.Candidates = e.loadCandidates(ctx, c.ID)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (e *Engine) GetCycle(ctx context.Context, id string) (Cycle, error) {
	var c Cycle
	err := e.store.DB().QueryRowContext(ctx, `
		SELECT id, target_type, target_id, mode, max_generations, generations_run,
		       baseline_score, best_score, status, summary_zh, cost_usd, budget_cap_usd, trace_run_id, created_at, updated_at
		FROM rsi_cycles WHERE id = ?`, id).Scan(
		&c.ID, &c.TargetType, &c.TargetID, &c.Mode, &c.MaxGenerations, &c.GenerationsRun,
		&c.BaselineScore, &c.BestScore, &c.Status, &c.SummaryZh, &c.CostUSD, &c.BudgetCapUSD,
		&c.TraceRunID, &c.CreatedAt, &c.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Cycle{}, ErrCycleNotFound
	}
	if err != nil {
		return Cycle{}, err
	}
	c.Candidates = e.loadCandidates(ctx, c.ID)
	return c, nil
}

func (e *Engine) ListLearnedRules(ctx context.Context) ([]LearnedRule, error) {
	rows, err := e.store.DB().QueryContext(ctx, `
		SELECT id, rule_type, scope_key, version, active, title, payload_json, previous_payload_json, source_cycle_id, source_candidate_id, created_at
		FROM rsi_learned_rules ORDER BY active DESC, created_at DESC LIMIT 40`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]LearnedRule, 0)
	for rows.Next() {
		var r LearnedRule
		var act int
		if rows.Scan(&r.ID, &r.RuleType, &r.ScopeKey, &r.Version, &act, &r.Title, &r.PayloadJSON, &r.PreviousPayload, &r.SourceCycleID, &r.SourceCandidateID, &r.CreatedAt) == nil {
			r.Active = act != 0
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

func (e *Engine) loadCandidates(ctx context.Context, cycleID string) []Candidate {
	rows, err := e.store.DB().QueryContext(ctx, `
		SELECT id, cycle_id, generation, hypothesis_zh, patch_diff, candidate_payload_json,
		       eval_run_id, score_before, score_after, safety_passed, decision, decision_reason, created_at
		FROM rsi_candidates WHERE cycle_id = ? ORDER BY generation ASC`, cycleID)
	if err != nil {
		return []Candidate{}
	}
	defer rows.Close()
	out := make([]Candidate, 0)
	for rows.Next() {
		var cand Candidate
		var safeFlag int
		if rows.Scan(
			&cand.ID, &cand.CycleID, &cand.Generation, &cand.HypothesisZh, &cand.PatchDiff, &cand.CandidatePayload,
			&cand.EvalRunID, &cand.ScoreBefore, &cand.ScoreAfter, &safeFlag, &cand.Decision, &cand.DecisionReason, &cand.CreatedAt,
		) == nil {
			cand.SafetyPassed = safeFlag != 0
			out = append(out, cand)
		}
	}
	return out
}

func bumpMinorVersion(v string) string {
	parts := strings.Split(strings.TrimSpace(v), ".")
	if len(parts) == 2 {
		var maj, minV int
		if _, err := fmt.Sscanf(v, "%d.%d", &maj, &minV); err == nil {
			return fmt.Sprintf("%d.%d", maj, minV+1)
		}
	}
	return "1.1"
}
