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

func (e *Engine) saveCycle(ctx context.Context, c Cycle, evidence map[string]gateEvidence) error {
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
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO rsi_cycle_baselines (cycle_id, base_skill_json, revision_id, previous_rule_id)
			VALUES (?, ?, ?, ?)`, c.ID, c.baseline.Base, c.baseline.RevisionID, c.baseline.RuleID); err != nil {
			return err
		}
		for _, cand := range c.Candidates {
			if ev, ok := evidence[cand.ID]; ok {
				scores := make(map[string]float64)
				counts := make(map[string]int)
				for _, result := range ev.Cases {
					scores[result.Metric] += result.Score * 100
					counts[result.Metric]++
				}
				for metric := range scores {
					scores[metric] /= float64(counts[metric])
				}
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO eval_runs
					(id, suite_name, mode, label, skill_id, model, overall_score, metrics_json, cases_json, total_cost, created_at)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, ev.ID, "rsi_"+c.TargetType+"_v1",
					c.Mode, fmt.Sprintf("RSI %s · 第 %d 代", c.TargetID, cand.Generation), c.TargetID, ev.Model,
					cand.ScoreAfter, mustJSON(scores), mustJSON(ev.Cases), ev.Cost, cand.CreatedAt); err != nil {
					return err
				}
			}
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

type skillHead struct {
	Base       string
	RevisionID string
	RuleID     string
}

type queryRower interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readSkillHead(ctx context.Context, q queryRower, id, base string) (skillHead, error) {
	h := skillHead{Base: base}
	var storedBase, revisionID, ruleID string
	err := q.QueryRowContext(ctx, `
		SELECT base_skill_json, revision_id, COALESCE(rule_id, '')
		FROM rsi_skill_heads WHERE skill_id = ?`, id).Scan(&storedBase, &revisionID, &ruleID)
	if errors.Is(err, sql.ErrNoRows) {
		return h, nil
	}
	if err != nil {
		return skillHead{}, err
	}
	h.RevisionID = revisionID
	if storedBase == base {
		h.RuleID = ruleID
	}
	return h, nil
}

func (e *Engine) skillSnapshot(ctx context.Context, id string) (skills.Skill, skillHead, error) {
	if e.skills == nil {
		return skills.Skill{}, skillHead{}, ErrInvalidTarget
	}
	var active skills.Skill
	var head skillHead
	err := e.skills.WithBase(id, func(base skills.Skill) error {
		active = base
		var err error
		head, err = readSkillHead(ctx, e.store.DB(), id, base.Snapshot())
		if err != nil || head.RuleID == "" {
			return err
		}
		var payload string
		if err := e.store.DB().QueryRowContext(ctx, `SELECT payload_json FROM rsi_learned_rules WHERE id = ?`, head.RuleID).Scan(&payload); err != nil {
			return err
		}
		return json.Unmarshal([]byte(payload), &active)
	})
	if errors.Is(err, skills.ErrSkillNotFound) {
		err = ErrInvalidTarget
	}
	return active, head, err
}

func (e *Engine) withTargetTx(ctx context.Context, c Cycle, fn func(*sql.Tx, skillHead) error) error {
	if c.TargetType != "skill" {
		return e.store.WriteTx(ctx, func(tx *sql.Tx) error { return fn(tx, skillHead{}) })
	}
	if e.skills == nil {
		return ErrInvalidTarget
	}
	err := e.skills.WithBase(c.TargetID, func(base skills.Skill) error {
		return e.store.WriteTx(ctx, func(tx *sql.Tx) error {
			head, err := readSkillHead(ctx, tx, c.TargetID, base.Snapshot())
			if err != nil {
				return err
			}
			return fn(tx, head)
		})
	})
	if errors.Is(err, skills.ErrSkillNotFound) {
		return ErrOutdatedCycle
	}
	return err
}

func updateCycleStatus(ctx context.Context, tx *sql.Tx, id, from, to, at string) error {
	r, err := tx.ExecContext(ctx, `UPDATE rsi_cycles SET status = ?, updated_at = ? WHERE id = ? AND status = ?`, to, at, id, from)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrInvalidState
	}
	return nil
}

func writeSkillHead(ctx context.Context, tx *sql.Tx, id string, h skillHead) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO rsi_skill_heads (skill_id, base_skill_json, revision_id, rule_id)
		VALUES (?, ?, ?, NULLIF(?, ''))
		ON CONFLICT (skill_id) DO UPDATE SET base_skill_json = excluded.base_skill_json,
			revision_id = excluded.revision_id, rule_id = excluded.rule_id`, id, h.Base, h.RevisionID, h.RuleID)
	return err
}

func (e *Engine) PromoteCycle(ctx context.Context, cycleID string) (Cycle, LearnedRule, error) {
	c, err := e.GetCycle(ctx, cycleID)
	if err != nil {
		return Cycle{}, LearnedRule{}, err
	}
	if c.Status != "pending_approval" {
		return Cycle{}, LearnedRule{}, fmt.Errorf("%w: cycle status is %s", ErrInvalidState, c.Status)
	}
	best := bestCandidate(c)
	if best == nil {
		return Cycle{}, LearnedRule{}, ErrOutdatedCycle
	}

	recheck, err := e.preflight(ctx, c, best)
	if err != nil {
		return Cycle{}, LearnedRule{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	rule := LearnedRule{
		ID: genRSIID(), ScopeKey: c.TargetID, Active: true, PayloadJSON: best.CandidatePayload,
		SourceCycleID: c.ID, SourceCandidateID: best.ID, CreatedAt: now,
	}
	err = e.withTargetTx(ctx, c, func(tx *sql.Tx, head skillHead) error {
		stored := skillHead{}
		err := tx.QueryRowContext(ctx, `
			SELECT base_skill_json, revision_id, previous_rule_id FROM rsi_cycle_baselines WHERE cycle_id = ?`, c.ID).
			Scan(&stored.Base, &stored.RevisionID, &stored.RuleID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrOutdatedCycle
		}
		if err != nil {
			return err
		}
		if c.TargetType == "skill" && stored != head {
			return ErrOutdatedCycle
		}
		if recheck != nil {
			if err := recheck(tx); err != nil {
				return err
			}
		}
		if err := updateCycleStatus(ctx, tx, c.ID, "pending_approval", "promoted", now); err != nil {
			return err
		}

		switch c.TargetType {
		case "skill":
			var updated, previous skills.Skill
			rule.PreviousPayload = head.Base
			if head.RuleID != "" {
				if err := tx.QueryRowContext(ctx, `SELECT payload_json FROM rsi_learned_rules WHERE id = ?`, head.RuleID).Scan(&rule.PreviousPayload); err != nil {
					return err
				}
			}
			if json.Unmarshal([]byte(rule.PreviousPayload), &previous) != nil ||
				json.Unmarshal([]byte(best.CandidatePayload), &updated) != nil ||
				!isAdditiveSkill(previous, updated) {
				return ErrInvalidState
			}
			updated.Version = bumpMinorVersion(previous.Version)
			updated.Builtin = false
			rule.PayloadJSON = updated.Snapshot()
			rule.RuleType = "skill_version"
			rule.Title = fmt.Sprintf("%s (v%s)", updated.Name, updated.Version)
			// Retire the current override even if a new manual base has superseded it.
			if _, err := tx.ExecContext(ctx, `
				UPDATE rsi_learned_rules SET active = 0 WHERE id = (SELECT rule_id FROM rsi_skill_heads WHERE skill_id = ?)`, c.TargetID); err != nil {
				return err
			}
		case "bilingual_rule":
			var p bilingualAlias
			if err := json.Unmarshal([]byte(best.CandidatePayload), &p); err != nil {
				return err
			}
			if err := ensureCourse(ctx, tx, c.TargetID); err != nil {
				return err
			}
			present, err := courseHasAliasEvidence(ctx, tx, c.TargetID, p)
			if err != nil {
				return err
			}
			if !present {
				return ErrOutdatedCycle
			}
			duplicate, err := hasAlias(ctx, tx, c.TargetID, p.TermZh)
			if err != nil {
				return err
			}
			if duplicate {
				return ErrOutdatedCycle
			}
			rule.RuleType = "bilingual_alias"
			rule.Title = fmt.Sprintf("跨语言规则 %s → %s", p.TermZh, p.TermEn)
		default:
			return ErrInvalidState
		}
		if err := tx.QueryRowContext(ctx, `
			SELECT COALESCE(MAX(version), 0) + 1 FROM rsi_learned_rules WHERE rule_type = ? AND scope_key = ?`,
			rule.RuleType, rule.ScopeKey).Scan(&rule.Version); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO rsi_learned_rules
			(id, rule_type, scope_key, version, active, title, payload_json, previous_payload_json, source_cycle_id, source_candidate_id, created_at)
			VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?)`,
			rule.ID, rule.RuleType, rule.ScopeKey, rule.Version, rule.Title,
			rule.PayloadJSON, rule.PreviousPayload, rule.SourceCycleID, rule.SourceCandidateID, rule.CreatedAt); err != nil {
			return err
		}
		if c.TargetType == "skill" {
			return writeSkillHead(ctx, tx, c.TargetID, skillHead{Base: head.Base, RevisionID: rule.ID, RuleID: rule.ID})
		}
		return nil
	})
	if err != nil {
		return Cycle{}, LearnedRule{}, err
	}
	c.Status, c.UpdatedAt, c.CanRollback = "promoted", now, true
	return c, rule, nil
}

func (e *Engine) RollbackCycle(ctx context.Context, cycleID string) (Cycle, error) {
	c, err := e.GetCycle(ctx, cycleID)
	if err != nil {
		return Cycle{}, err
	}
	if c.Status != "promoted" {
		return Cycle{}, ErrInvalidState
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	err = e.withTargetTx(ctx, c, func(tx *sql.Tx, head skillHead) error {
		var ruleID string
		err := tx.QueryRowContext(ctx, `
			SELECT id FROM rsi_learned_rules WHERE source_cycle_id = ? AND active = 1 ORDER BY version DESC LIMIT 1`, cycleID).Scan(&ruleID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrOutdatedCycle
		}
		if err != nil {
			return err
		}
		if c.TargetType == "skill" && head.RuleID != ruleID {
			return ErrOutdatedCycle
		}
		if err := updateCycleStatus(ctx, tx, cycleID, "promoted", "rolled_back", now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE rsi_learned_rules SET active = 0 WHERE source_cycle_id = ?`, cycleID); err != nil {
			return err
		}
		if c.TargetType == "skill" {
			var previous string
			if err := tx.QueryRowContext(ctx, `SELECT previous_rule_id FROM rsi_cycle_baselines WHERE cycle_id = ?`, cycleID).Scan(&previous); err != nil {
				return err
			}
			if previous != "" {
				if _, err := tx.ExecContext(ctx, `UPDATE rsi_learned_rules SET active = 1 WHERE id = ?`, previous); err != nil {
					return err
				}
			}
			return writeSkillHead(ctx, tx, c.TargetID, skillHead{Base: head.Base, RevisionID: genRSIID(), RuleID: previous})
		}
		return nil
	})
	if err != nil {
		return Cycle{}, err
	}
	c.Status, c.UpdatedAt = "rolled_back", now
	return c, nil
}

func ensureCourse(ctx context.Context, q queryRower, id string) error {
	var found bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM courses WHERE id = ?)`, id).Scan(&found); err != nil {
		return err
	}
	if !found {
		return ErrInvalidTarget
	}
	return nil
}

func hasAlias(ctx context.Context, q queryRower, course, term string) (bool, error) {
	var found bool
	err := q.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM rsi_learned_rules
			WHERE rule_type = 'bilingual_alias' AND scope_key = ? AND active = 1
				AND CASE WHEN json_valid(payload_json) THEN json_extract(payload_json, '$.term_zh') END = ?)`, course, term).Scan(&found)
	return found, err
}

func (e *Engine) ListCycles(ctx context.Context, limit int) ([]Cycle, error) {
	if limit <= 0 || limit > 40 {
		limit = 20
	}
	rows, err := e.store.DB().QueryContext(ctx, `
		SELECT id, target_type, target_id, mode, max_generations, generations_run,
		       baseline_score, best_score, status, summary_zh, cost_usd, budget_cap_usd, trace_run_id, created_at, updated_at
			FROM rsi_cycles ORDER BY created_at DESC, id LIMIT ?`, limit)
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
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := e.populateCycle(ctx, &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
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
	if err := e.populateCycle(ctx, &c); err != nil {
		return Cycle{}, err
	}
	return c, nil
}

func (e *Engine) populateCycle(ctx context.Context, c *Cycle) error {
	var err error
	c.Candidates, err = e.loadCandidates(ctx, c.ID)
	if err != nil || c.Status != "promoted" {
		return err
	}
	var activeID string
	err = e.store.DB().QueryRowContext(ctx, `
		SELECT id FROM rsi_learned_rules WHERE source_cycle_id = ? AND active = 1 ORDER BY version DESC LIMIT 1`, c.ID).Scan(&activeID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if c.TargetType != "skill" {
		c.CanRollback = true
		return nil
	}
	_, head, err := e.skillSnapshot(ctx, c.TargetID)
	if errors.Is(err, ErrInvalidTarget) {
		return nil
	}
	c.CanRollback = head.RuleID == activeID
	return err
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
		if err := rows.Scan(&r.ID, &r.RuleType, &r.ScopeKey, &r.Version, &act, &r.Title, &r.PayloadJSON, &r.PreviousPayload, &r.SourceCycleID, &r.SourceCandidateID, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.Active = act != 0
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		r := &out[i]
		if r.Active && r.RuleType == "skill_version" {
			_, head, err := e.skillSnapshot(ctx, r.ScopeKey)
			if err != nil && !errors.Is(err, ErrInvalidTarget) {
				return nil, err
			}
			r.Active = head.RuleID == r.ID
		}
	}
	return out, nil
}

func (e *Engine) loadCandidates(ctx context.Context, cycleID string) ([]Candidate, error) {
	rows, err := e.store.DB().QueryContext(ctx, `
		SELECT id, cycle_id, generation, hypothesis_zh, patch_diff, candidate_payload_json,
		       eval_run_id, score_before, score_after, safety_passed, decision, decision_reason, created_at
		FROM rsi_candidates WHERE cycle_id = ? ORDER BY generation ASC`, cycleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Candidate, 0)
	for rows.Next() {
		var cand Candidate
		var safeFlag int
		if err := rows.Scan(
			&cand.ID, &cand.CycleID, &cand.Generation, &cand.HypothesisZh, &cand.PatchDiff, &cand.CandidatePayload,
			&cand.EvalRunID, &cand.ScoreBefore, &cand.ScoreAfter, &safeFlag, &cand.Decision, &cand.DecisionReason, &cand.CreatedAt,
		); err != nil {
			return nil, err
		}
		cand.SafetyPassed = safeFlag != 0
		out = append(out, cand)
	}
	return out, rows.Err()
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
