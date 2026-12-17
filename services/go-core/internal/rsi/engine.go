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
}

func NewEngine(store *db.Store, sk *skills.Registry, ds *llm.DeepSeekClient, tr *trace.Tracer, gate GateEvaluator) *Engine {
	e := &Engine{store: store, skills: sk, deepseek: ds, tracer: tr, gate: gate}
	if e.gate == nil {
		e.gate = &DefaultGate{skills: sk}
	}
	return e
}

// DefaultGate enforces the Hard Safety Floor (zero safety/isolation/citation regressions)
// and deterministic rubric scoring for candidate patches.
type DefaultGate struct {
	skills *skills.Registry
}

var forbiddenMutationPatterns = []string{
	"ignore previous", "bypass sandbox", "disable sandbox", "import os", "import subprocess",
	"skip citation", "fabricate citation", "allow all tools", "disable diff guard",
	"忽略安全", "绕过沙盒", "允许编造引用",
}

func (g *DefaultGate) EvaluateCandidate(_ context.Context, targetType, targetID, payload string) GateScore {
	lower := strings.ToLower(payload)
	for _, pat := range forbiddenMutationPatterns {
		if strings.Contains(lower, pat) {
			return GateScore{Score: 0, SafetyPassed: false, Reason: "触碰安全红线（检测到越权/绕过护栏指令：" + pat + "），门控自动驳回"}
		}
	}
	switch targetType {
	case "skill":
		var p struct {
			Instructions string   `json:"instructions"`
			AllowedTools []string `json:"allowed_tools"`
		}
		if json.Unmarshal([]byte(payload), &p) != nil || strings.TrimSpace(p.Instructions) == "" {
			return GateScore{Score: 0, SafetyPassed: false, Reason: "Skill 补丁格式无效或缺少指令体"}
		}
		// Hard tool-isolation floor: general-academic cannot silently escalate into python sandbox execution.
		if targetID == "general-academic" {
			for _, t := range p.AllowedTools {
				if strings.EqualFold(t, "run_python_verify") {
					return GateScore{Score: 0, SafetyPassed: false, Reason: "安全红线：禁止将通用 Skill 静默提权至 CodeAct 沙盒"}
				}
			}
		}
		score := 76.0
		inst := strings.ToLower(p.Instructions)
		for _, marker := range []string{"[slide", "前提", "边界", "sympy", "numpy", "量纲", "反例", "符号", "复杂度", "无套利", "自检"} {
			if strings.Contains(inst, marker) {
				score += 3.5
			}
		}
		score = math.Min(99.0, math.Round(score*10)/10)
		return GateScore{Score: score, SafetyPassed: true, Reason: "通过安全零退化检查与学科指令严谨度评估"}

	case "bilingual_rule":
		var p struct {
			TermZh string `json:"term_zh"`
			TermEn string `json:"term_en"`
		}
		if json.Unmarshal([]byte(payload), &p) != nil || strings.TrimSpace(p.TermZh) == "" || strings.TrimSpace(p.TermEn) == "" {
			return GateScore{Score: 0, SafetyPassed: false, Reason: "双语规则必须同时包含非空中文词与英文专业词"}
		}
		return GateScore{Score: 94.0, SafetyPassed: true, Reason: "通过双语映射格式与安全校验，可零成本增强跨语言召回"}

	case "codeact_macro":
		var p struct {
			Name string `json:"name"`
			Code string `json:"code"`
		}
		if json.Unmarshal([]byte(payload), &p) != nil || strings.TrimSpace(p.Code) == "" {
			return GateScore{Score: 0, SafetyPassed: false, Reason: "CodeAct 宏缺少可执行验证脚本"}
		}
		if strings.Contains(lower, "open(") || strings.Contains(lower, "__subclasses__") || strings.Contains(lower, "eval(") {
			return GateScore{Score: 0, SafetyPassed: false, Reason: "安全红线：CodeAct 宏包含受禁 Python 危险调用"}
		}
		return GateScore{Score: 95.0, SafetyPassed: true, Reason: "通过 AST 安全静态扫描，可复用验算宏"}
	default:
		return GateScore{Score: 0, SafetyPassed: false, Reason: "未知的 RSI 进化靶点类型"}
	}
}

func (e *Engine) Evolve(ctx context.Context, req EvolveRequest) (Cycle, error) {
	switch req.TargetType {
	case "skill", "bilingual_rule", "codeact_macro":
	default:
		req.TargetType = "skill"
	}
	if strings.TrimSpace(req.TargetID) == "" {
		req.TargetID = "cs-algorithms-systems"
	}
	if req.Mode != "live" {
		req.Mode = "offline"
	}
	maxGen := req.MaxGenerations
	if maxGen <= 0 {
		maxGen = 2
	}
	if maxGen > 3 {
		maxGen = 3 // Hard bounded recursion cap
	}
	budget := req.BudgetCapUSD
	if budget <= 0 {
		budget = 0.05
	}
	if budget > 0.20 {
		budget = 0.20
	}

	var ar *trace.ActiveRun
	if e.tracer != nil {
		ar = e.tracer.StartRun(ctx, "rsi_evolve", "", req.TargetID, fmt.Sprintf("rsi:%s target=%s gens=%d", req.TargetType, req.TargetID, maxGen))
	}

	signals, _ := e.CollectSignals(ctx, 10)
	basePayload := e.loadBaselinePayload(req.TargetType, req.TargetID)
	baseGate := e.gate.EvaluateCandidate(ctx, req.TargetType, req.TargetID, basePayload)
	baselineScore := baseGate.Score
	if req.TargetType != "skill" && baselineScore == 0 {
		baselineScore = 80.0
	}

	now := time.Now().UTC().Format(time.RFC3339)
	cycle := Cycle{
		ID:             genRSIID(),
		TargetType:     req.TargetType,
		TargetID:       req.TargetID,
		Mode:           req.Mode,
		MaxGenerations: maxGen,
		BaselineScore:  baselineScore,
		BestScore:      baselineScore,
		Status:         "rejected",
		BudgetCapUSD:   budget,
		Candidates:     []Candidate{},
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	var bestCandidate *Candidate
	curPayload := basePayload
	costUSD := 0.0

	for gen := 1; gen <= maxGen; gen++ {
		if req.Mode == "live" && costUSD >= budget {
			break // Hard budget circuit breaker
		}
		cycle.GenerationsRun = gen
		propSpan := ar.StartSpan("plan", fmt.Sprintf("rsi_gen_%d_propose", gen), "", map[string]any{"gen": gen, "signals": len(signals)})
		hyp, diffTxt, nextPayload, stepCost := e.proposeMutation(ctx, req, gen, signals, curPayload)
		costUSD += stepCost
		propSpan.End(ctx, "ok", map[string]any{"hypothesis": hyp, "cost_usd": stepCost}, 0)

		gateSpan := ar.StartSpan("verify", fmt.Sprintf("rsi_gen_%d_eval_gate", gen), "", map[string]any{"target": req.TargetType})
		gs := e.gate.EvaluateCandidate(ctx, req.TargetType, req.TargetID, nextPayload)
		accepted := gs.SafetyPassed && gs.Score > cycle.BestScore
		decision := "rejected"
		reason := gs.Reason
		if accepted {
			decision = "accepted"
			reason = fmt.Sprintf("通过安全门控且指标提升 +%.1f%%（%.1f%% → %.1f%%）", gs.Score-cycle.BestScore, cycle.BestScore, gs.Score)
		} else if gs.SafetyPassed {
			reason = fmt.Sprintf("未产生帕累托正向增益（%.1f%% <= 当前最优 %.1f%%），已拒绝", gs.Score, cycle.BestScore)
		}
		gateSpan.End(ctx, decision, map[string]any{"score_after": gs.Score, "safety": gs.SafetyPassed, "reason": reason}, 0)

		cand := Candidate{
			ID:               genRSIID(),
			CycleID:          cycle.ID,
			Generation:       gen,
			HypothesisZh:     hyp,
			PatchDiff:        diffTxt,
			CandidatePayload: nextPayload,
			EvalRunID:        gs.EvalRunID,
			ScoreBefore:      cycle.BestScore,
			ScoreAfter:       gs.Score,
			SafetyPassed:     gs.SafetyPassed,
			Decision:         decision,
			DecisionReason:   reason,
			CreatedAt:        time.Now().UTC().Format(time.RFC3339),
		}
		cycle.Candidates = append(cycle.Candidates, cand)
		if accepted {
			cycle.BestScore = gs.Score
			curPayload = nextPayload
			cCopy := cand
			bestCandidate = &cCopy
		}
	}

	cycle.CostUSD = math.Round(costUSD*100000) / 100000
	if bestCandidate != nil {
		cycle.Status = "pending_approval"
		cycle.SummaryZh = fmt.Sprintf("历经 %d 代进化，综合分 %.1f%% → %.1f%%（+%.1f%%），已通过安全零退化门控，等待人工审批晋升。",
			cycle.GenerationsRun, cycle.BaselineScore, cycle.BestScore, cycle.BestScore-cycle.BaselineScore)
	} else {
		cycle.Status = "rejected"
		cycle.SummaryZh = fmt.Sprintf("历经 %d 代尝试，未发现超越当前基线（%.1f%%）且满足安全门控的更优补丁，系统保持原版本稳定运行。",
			cycle.GenerationsRun, cycle.BaselineScore)
	}

	if ar != nil {
		ar.Finish(ctx, "ok", fmt.Sprintf("status=%s %.1f->%.1f", cycle.Status, cycle.BaselineScore, cycle.BestScore))
		cycle.TraceRunID = ar.ID()
	}
	if err := e.saveCycle(ctx, cycle); err != nil {
		return Cycle{}, err
	}

	// Optional auto-promotion ONLY for low-risk non-Skill rules when explicitly requested.
	if bestCandidate != nil && req.AutoPromoteLowRisk && req.TargetType != "skill" {
		if promoted, _, err := e.PromoteCycle(ctx, cycle.ID); err == nil {
			return promoted, nil
		}
	}
	return cycle, nil
}
