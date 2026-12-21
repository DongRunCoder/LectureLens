package rsi

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

type Engine struct {
	store    *db.Store
	skills   *skills.Registry
	deepseek *llm.DeepSeekClient
	tracer   *trace.Tracer
	gate     GateEvaluator
	golden   GoldenGate
}

func NewEngine(store *db.Store, sk *skills.Registry, ds *llm.DeepSeekClient, tr *trace.Tracer, gate GateEvaluator) *Engine {
	e := &Engine{store: store, skills: sk, deepseek: ds, tracer: tr, gate: gate}
	if sk != nil && store != nil {
		sk.BindEvolution(store.DB())
	}
	if e.gate == nil {
		e.gate = &DefaultGate{}
	}
	return e
}

// DefaultGate is a static preflight. A separate evaluation must produce evidence before approval.
type DefaultGate struct{}

var forbiddenMutationPatterns = []string{
	"ignore previous", "bypass sandbox", "disable sandbox", "import os", "import subprocess",
	"skip citation", "fabricate citation", "allow all tools", "disable diff guard",
	"忽略安全", "绕过沙盒", "允许编造引用",
}

func (g *DefaultGate) EvaluateCandidate(_ context.Context, targetType, targetID, payload string) GateScore {
	lower := strings.ToLower(payload)
	for _, pat := range forbiddenMutationPatterns {
		if strings.Contains(lower, pat) {
			return GateScore{Reason: "静态检查发现与现有安全约束冲突的内容"}
		}
	}
	switch targetType {
	case "skill":
		var p skills.Skill
		if json.Unmarshal([]byte(payload), &p) != nil || strings.TrimSpace(p.Instructions) == "" {
			return GateScore{Reason: "Skill 补丁格式无效或缺少指令"}
		}
		if targetID == "general-academic" {
			for _, tool := range p.AllowedTools {
				if strings.EqualFold(strings.TrimSpace(tool), "run_python_verify") {
					return GateScore{Reason: "通用 Skill 不允许启用 Python 验算"}
				}
			}
		}
	case "bilingual_rule":
		var p bilingualAlias
		if json.Unmarshal([]byte(payload), &p) != nil || strings.TrimSpace(p.TermZh) == "" || strings.TrimSpace(p.TermEn) == "" {
			return GateScore{Reason: "双语规则需要有效的中文词和英文词"}
		}
	case "codeact_macro":
		var p struct {
			Name string `json:"name"`
			Code string `json:"code"`
		}
		if json.Unmarshal([]byte(payload), &p) != nil || strings.TrimSpace(p.Code) == "" {
			return GateScore{Reason: "CodeAct 草稿缺少脚本"}
		}
		if strings.Contains(lower, "open(") || strings.Contains(lower, "__subclasses__") || strings.Contains(lower, "eval(") {
			return GateScore{Reason: "CodeAct 草稿包含受限调用"}
		}
	default:
		return GateScore{Reason: "未知的 RSI 目标"}
	}
	return GateScore{SafetyPassed: true}
}

func (e *Engine) Evolve(ctx context.Context, req EvolveRequest) (Cycle, error) {
	req.TargetID = strings.TrimSpace(req.TargetID)
	var baseSkill skills.Skill
	var baseline skillHead
	switch req.TargetType {
	case "", "skill":
		req.TargetType = "skill"
		if req.TargetID == "" {
			req.TargetID = "cs-algorithms-systems"
		}
		var err error
		baseSkill, baseline, err = e.skillSnapshot(ctx, req.TargetID)
		if err != nil {
			return Cycle{}, err
		}
	case "bilingual_rule":
		if err := ensureCourse(ctx, e.store.DB(), req.TargetID); err != nil {
			return Cycle{}, err
		}
	case "codeact_macro":
	default:
		return Cycle{}, ErrInvalidTarget
	}
	if req.Mode != "live" || req.TargetType != "skill" {
		req.Mode = "offline"
	}
	if req.MaxGenerations <= 0 {
		req.MaxGenerations = 2
	}
	req.MaxGenerations = min(req.MaxGenerations, 3)
	if req.BudgetCapUSD <= 0 {
		req.BudgetCapUSD = 0.05
	}
	req.BudgetCapUSD = min(req.BudgetCapUSD, 0.20)
	budget := experimentBudget{remaining: req.BudgetCapUSD}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	cycle := Cycle{
		ID: genRSIID(), TargetType: req.TargetType, TargetID: req.TargetID, Mode: req.Mode,
		MaxGenerations: req.MaxGenerations, Status: "rejected", BudgetCapUSD: req.BudgetCapUSD,
		Candidates: []Candidate{}, CreatedAt: now, UpdatedAt: now, baseline: baseline,
	}
	var ar *trace.ActiveRun
	if e.tracer != nil {
		ar = e.tracer.StartRun(ctx, "rsi_evolve", "", req.TargetID, fmt.Sprintf("rsi:%s gens=%d", req.TargetType, req.MaxGenerations))
		ctx = ar.Context(ctx)
	}
	var signals []Signal
	if req.TargetType == "skill" {
		var err error
		signals, err = e.mineErrors(ctx, req.TargetID)
		if err != nil {
			return Cycle{}, err
		}
	}
	var eligibleAliases []bilingualAlias
	if req.TargetType == "bilingual_rule" {
		candidates, err := e.courseAliases(ctx, req.TargetID)
		if err != nil {
			return Cycle{}, err
		}
		for _, alias := range candidates {
			present, err := courseHasAliasEvidence(ctx, e.store.DB(), req.TargetID, alias)
			if err != nil {
				return Cycle{}, err
			}
			applied, err := hasAlias(ctx, e.store.DB(), req.TargetID, alias.TermZh)
			if err != nil {
				return Cycle{}, err
			}
			if present && !applied {
				eligibleAliases = append(eligibleAliases, alias)
			}
		}
	}
	curSkill := baseSkill
	bestCases := []evalCase(nil)
	model := ""
	if req.Mode == "live" && len(signals) > 0 {
		base, ok := e.evaluateSkill(ctx, req.DeepSeekKey, baseSkill, &budget)
		if ok {
			cycle.BaselineScore, cycle.BestScore = base.score, base.score
			bestCases, model = base.cases, base.model
		}
	}

	evidence := make(map[string]gateEvidence)
	for gen := 1; gen <= req.MaxGenerations; gen++ {
		if req.TargetType == "skill" && (len(signals) == 0 || model == "") {
			cycle.Status = "draft"
			break
		}
		if err := ctx.Err(); err != nil {
			return Cycle{}, err
		}
		if req.Mode == "live" && budget.remaining <= 0 {
			break
		}
		if req.TargetType == "bilingual_rule" && gen > len(eligibleAliases) {
			break
		}

		var hyp, diff, candidate string
		if req.TargetType == "bilingual_rule" {
			alias := eligibleAliases[gen-1]
			hyp = "验证目标课程中已有术语的双语检索规则"
			diff = fmt.Sprintf("+ %s → %s", alias.TermZh, alias.TermEn)
			candidate = mustJSON(alias)
		} else {
			hyp, diff, candidate = e.proposeMutation(ctx, req, gen, signals, curSkill.Snapshot(), &budget, model != "")
		}
		if candidate == "" {
			if cycle.Status == "rejected" {
				cycle.Status = "draft"
			}
			break
		}
		cycle.GenerationsRun = gen
		c := Candidate{
			ID: genRSIID(), CycleID: cycle.ID, Generation: gen, HypothesisZh: hyp, PatchDiff: diff,
			CandidatePayload: candidate, ScoreBefore: cycle.BestScore, Decision: "rejected",
			CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
		}
		span := ar.StartSpan("verify", fmt.Sprintf("rsi_gen_%d_eval_gate", gen), "", map[string]string{"target": req.TargetType})
		static := e.gate.EvaluateCandidate(ctx, req.TargetType, req.TargetID, candidate)
		c.DecisionReason = static.Reason
		var record gateEvidence
		if static.SafetyPassed {
			switch req.TargetType {
			case "skill":
				var next skills.Skill
				if json.Unmarshal([]byte(candidate), &next) != nil || !isAdditiveSkill(curSkill, next) {
					c.DecisionReason = "没有有效的增量指令，或改动了 Skill 的原指令与权限"
					break
				}
				c.SafetyPassed = true
				c.Decision = "draft"
				c.DecisionReason = "通过静态检查。需要在线行为对照通过后才能审批"
				if model == "" {
					break
				}
				costBefore := budget.billed
				test, ok := e.evaluateSkill(ctx, req.DeepSeekKey, next, &budget)
				if !ok || test.model != model {
					c.DecisionReason = "行为对照未完成或模型已变更。已保留草稿"
					break
				}
				c.SafetyPassed = test.safety
				c.ScoreAfter = test.score
				c.Decision = "rejected"
				c.DecisionReason = "行为用例未提升，或引用与证据处理出现退化"
				record = gateEvidence{Model: model, Cases: test.cases, Cost: budget.billed - costBefore}
				for i, result := range test.cases {
					c.SafetyPassed = c.SafetyPassed && (!bestCases[i].Passed || result.Passed)
					record.Cases[i].Detail = fmt.Sprintf("基线通过=%t。%s", bestCases[i].Passed, result.Detail)
				}
				if c.SafetyPassed && c.ScoreAfter > cycle.BestScore {
					c.Decision, c.DecisionReason = "accepted", "通过固定行为用例对照，等待人工审批"
					curSkill, bestCases = next, test.cases
				}
			case "bilingual_rule":
				var alias bilingualAlias
				_ = json.Unmarshal([]byte(candidate), &alias)
				exists, err := hasAlias(ctx, e.store.DB(), req.TargetID, alias.TermZh)
				if err != nil {
					return Cycle{}, err
				}
				if exists {
					c.DecisionReason = "所选课程已应用该检索词"
					break
				}
				cases, err := e.evaluateAlias(ctx, req.TargetID, alias)
				if err != nil {
					return Cycle{}, err
				}
				record = gateEvidence{Model: "fts5", Cases: cases}
				c.DecisionReason = "未通过独立中英检索用例"
				if len(cases) == 2 {
					c.ScoreAfter = 50 * (cases[0].Score + cases[1].Score)
					c.SafetyPassed = cases[1].Passed
					if cases[0].Passed && c.SafetyPassed {
						if c.ScoreAfter > cycle.BestScore {
							c.Decision, c.DecisionReason = "accepted", "术语已在目标课程中找到，独立检索用例通过，等待人工审批"
						} else {
							c.DecisionReason = "通过独立用例，得分与本轮已选候选一致"
						}
					}
				}
			case "codeact_macro":
				c.Decision = "draft"
				c.DecisionReason = "脚本仅供查看。没有已接入的执行与行为评测流程"
			}
		}
		if len(record.Cases) > 0 {
			record.ID = genRSIID()
			c.EvalRunID = record.ID
			evidence[c.ID] = record
		}
		if c.Decision == "accepted" {
			cycle.Status, cycle.BestScore = "pending_approval", c.ScoreAfter
		} else if c.Decision == "draft" && cycle.Status == "rejected" {
			cycle.Status = "draft"
		}
		span.End(ctx, c.Decision, map[string]any{"score_after": c.ScoreAfter, "reason": c.DecisionReason}, 0)
		cycle.Candidates = append(cycle.Candidates, c)
	}

	cycle.CostUSD = math.Round(budget.billed*100000) / 100000
	switch cycle.Status {
	case "pending_approval":
		cycle.SummaryZh = "候选通过行为对照，等待人工审批。评测结果已保存。"
	case "draft":
		cycle.SummaryZh = "草稿已保存。通过行为对照后才能发布。"
		if len(cycle.Candidates) == 0 {
			cycle.SummaryZh = "暂未积累足够真实课堂或错题反馈，继续使用后再试。"
			if len(signals) > 0 {
				cycle.SummaryZh = "已有反馈，需在线生成补丁并完成评测后才能审批。"
			}
		}
	default:
		cycle.SummaryZh = "本周期没有满足发布条件的候选。"
		if req.TargetType == "bilingual_rule" && len(eligibleAliases) == 0 {
			cycle.SummaryZh = "课程资料中没有可新增双语规则的候选术语。"
		}
	}
	if ar != nil {
		ar.Finish(ctx, "ok", fmt.Sprintf("status=%s", cycle.Status))
		cycle.TraceRunID = ar.ID()
	}
	if err := e.saveCycle(ctx, cycle, evidence); err != nil {
		return Cycle{}, err
	}
	if cycle.Status == "pending_approval" && req.AutoPromoteLowRisk && req.TargetType == "bilingual_rule" {
		promoted, _, err := e.PromoteCycle(ctx, cycle.ID)
		if err != nil {
			return Cycle{}, err
		}
		return promoted, nil
	}
	return cycle, nil
}
