package rsi

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
)

var (
	ErrCycleNotFound = errors.New("rsi cycle not found")
	ErrInvalidState  = errors.New("invalid rsi cycle state")
	ErrOutdatedCycle = errors.New("该候选的基线已变动或没有快照，请重新生成候选。")
	ErrInvalidTarget = errors.New("未找到指定的 RSI 目标。")
)

type Signal struct {
	Kind      string  `json:"kind"` // eval_gap | trace_retry | diff_revert | mastery_error
	Scope     string  `json:"scope"`
	SummaryZh string  `json:"summary_zh"`
	Detail    string  `json:"detail"`
	Severity  float64 `json:"severity"` // 0..1
}

type Candidate struct {
	ID               string  `json:"id"`
	CycleID          string  `json:"cycle_id"`
	Generation       int     `json:"generation"`
	HypothesisZh     string  `json:"hypothesis_zh"`
	PatchDiff        string  `json:"patch_diff"`
	CandidatePayload string  `json:"candidate_payload_json"`
	EvalRunID        string  `json:"eval_run_id,omitempty"`
	ScoreBefore      float64 `json:"score_before"`
	ScoreAfter       float64 `json:"score_after"`
	SafetyPassed     bool    `json:"safety_passed"`
	Decision         string  `json:"decision"` // accepted | rejected
	DecisionReason   string  `json:"decision_reason"`
	CreatedAt        string  `json:"created_at"`
}

type Cycle struct {
	ID             string      `json:"id"`
	TargetType     string      `json:"target_type"` // skill | bilingual_rule | codeact_macro
	TargetID       string      `json:"target_id"`
	Mode           string      `json:"mode"` // offline | live
	MaxGenerations int         `json:"max_generations"`
	GenerationsRun int         `json:"generations_run"`
	BaselineScore  float64     `json:"baseline_score"`
	BestScore      float64     `json:"best_score"`
	Status         string      `json:"status"` // pending_approval | promoted | rejected | rolled_back
	SummaryZh      string      `json:"summary_zh"`
	CostUSD        float64     `json:"cost_usd"`
	BudgetCapUSD   float64     `json:"budget_cap_usd"`
	TraceRunID     string      `json:"trace_run_id"`
	Candidates     []Candidate `json:"candidates"`
	CreatedAt      string      `json:"created_at"`
	UpdatedAt      string      `json:"updated_at"`
	CanRollback    bool        `json:"can_rollback"`
	baseline       skillHead
}

type LearnedRule struct {
	ID                string `json:"id"`
	RuleType          string `json:"rule_type"` // skill_version | bilingual_alias | codeact_macro
	ScopeKey          string `json:"scope_key"`
	Version           int    `json:"version"`
	Active            bool   `json:"active"`
	Title             string `json:"title"`
	PayloadJSON       string `json:"payload_json"`
	PreviousPayload   string `json:"previous_payload_json,omitempty"`
	SourceCycleID     string `json:"source_cycle_id"`
	SourceCandidateID string `json:"source_candidate_id"`
	CreatedAt         string `json:"created_at"`
}

type EvolveRequest struct {
	TargetType         string  `json:"target_type"` // skill | bilingual_rule | codeact_macro
	TargetID           string  `json:"target_id"`   // skill_id or course_id
	Mode               string  `json:"mode"`        // offline | live
	MaxGenerations     int     `json:"max_generations"`
	BudgetCapUSD       float64 `json:"budget_cap_usd"`
	AutoPromoteLowRisk bool    `json:"auto_promote_low_risk"`
	DeepSeekKey        string  `json:"-"`
}

type GateScore struct {
	Score        float64
	SafetyPassed bool
	EvalRunID    string
	Reason       string
}

// GateEvaluator runs isolated safety + regression checks before any candidate may be accepted.
type GateEvaluator interface {
	EvaluateCandidate(ctx context.Context, targetType, targetID, candidatePayload string) GateScore
}

func genRSIID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
