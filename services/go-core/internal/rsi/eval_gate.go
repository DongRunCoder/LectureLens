package rsi

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
)

// Run inference outside the write transaction, then revalidate its inputs
// alongside the skill head immediately before publication.
type GoldenGate func(context.Context, skills.Skill, skills.Skill) (func(*sql.Tx) error, error)

func (e *Engine) SetGoldenGate(gate GoldenGate) { e.golden = gate }

func bestCandidate(c Cycle) *Candidate {
	var best *Candidate
	for i := range c.Candidates {
		item := &c.Candidates[i]
		if item.Decision == "accepted" && item.SafetyPassed && item.EvalRunID != "" && (best == nil || item.ScoreAfter > best.ScoreAfter) {
			best = item
		}
	}
	return best
}

// ReviewPair is read-only. Only a safety-checked candidate based on the
// currently active revision can be evaluated or sent to a model.
func (e *Engine) ReviewPair(ctx context.Context, id string) (skills.Skill, skills.Skill, error) {
	c, err := e.GetCycle(ctx, id)
	if err != nil {
		return skills.Skill{}, skills.Skill{}, err
	}
	best := bestCandidate(c)
	if c.Status != "pending_approval" || c.TargetType != "skill" || best == nil {
		return skills.Skill{}, skills.Skill{}, ErrInvalidState
	}
	return e.reviewPair(ctx, c, best)
}

func (e *Engine) reviewPair(ctx context.Context, c Cycle, best *Candidate) (skills.Skill, skills.Skill, error) {
	var candidate skills.Skill
	active, head, err := e.skillSnapshot(ctx, c.TargetID)
	if err != nil {
		return active, candidate, err
	}
	var baseline skillHead
	err = e.store.DB().QueryRowContext(ctx, `SELECT base_skill_json,revision_id,previous_rule_id FROM rsi_cycle_baselines WHERE cycle_id=?`, c.ID).Scan(&baseline.Base, &baseline.RevisionID, &baseline.RuleID)
	if err != nil || head != baseline || json.Unmarshal([]byte(best.CandidatePayload), &candidate) != nil || !isAdditiveSkill(active, candidate) {
		return active, candidate, ErrOutdatedCycle
	}
	return active, candidate, nil
}

func (e *Engine) preflight(ctx context.Context, c Cycle, best *Candidate) (func(*sql.Tx) error, error) {
	if c.TargetType != "skill" {
		return nil, nil
	}
	active, candidate, err := e.reviewPair(ctx, c, best)
	if err != nil {
		return nil, err
	}
	if e.golden == nil {
		return nil, ErrInvalidState
	}

	check, err := e.golden(ctx, active, candidate)
	if err != nil {
		return nil, err
	}
	if check == nil {
		return nil, ErrInvalidState
	}
	return check, nil
}
