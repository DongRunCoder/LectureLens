package rsi

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
)

func (e *Engine) loadBaselinePayload(targetType, targetID string) string {
	switch targetType {
	case "skill":
		if e.skills != nil {
			sk := e.skills.Resolve(targetID)
			b, _ := json.Marshal(map[string]any{
				"id":                sk.ID,
				"name":              sk.Name,
				"domain":            sk.Domain,
				"version":           sk.Version,
				"description":       sk.Description,
				"allowed_tools":     sk.AllowedTools,
				"verifier_required": sk.VerifierRequired,
				"socratic_style":    sk.SocraticStyle,
				"instructions":      sk.Instructions,
			})
			return string(b)
		}
	case "bilingual_rule":
		return `{"term_zh":"","term_en":""}`
	case "codeact_macro":
		return `{"name":"","code":""}`
	}
	return "{}"
}

func (e *Engine) proposeMutation(
	ctx context.Context,
	req EvolveRequest,
	gen int,
	signals []Signal,
	curPayload string,
) (hypothesisZh, patchDiff, nextPayload string, costUSD float64) {
	// Live DeepSeek Reflector -> Mutator when mode == "live" and API key is configured.
	if req.Mode == "live" && strings.TrimSpace(req.DeepSeekKey) != "" && e.deepseek != nil && req.TargetType == "skill" {
		if h, d, p, c, ok := e.proposeSkillLive(ctx, req, gen, signals, curPayload); ok {
			return h, d, p, c
		}
	}

	switch req.TargetType {
	case "skill":
		return e.proposeSkillOffline(req.TargetID, gen, signals, curPayload)
	case "bilingual_rule":
		return e.proposeBilingualRuleOffline(gen, signals)
	case "codeact_macro":
		return e.proposeCodeActMacroOffline(req.TargetID, gen)
	default:
		return "无可用进化策略", "", curPayload, 0
	}
}

func (e *Engine) proposeSkillLive(
	ctx context.Context,
	req EvolveRequest,
	gen int,
	signals []Signal,
	curPayload string,
) (string, string, string, float64, bool) {
	payload, _ := json.Marshal(map[string]any{
		"generation":   gen,
		"skill_id":     req.TargetID,
		"current_json": curPayload,
		"signals":      signals,
	})
	temp := 0.2
	resp, err := e.deepseek.ChatComplete(ctx, req.DeepSeekKey, llm.ChatRequest{
		Model: "deepseek-chat", FeatureTag: "rsi_skill_mutator",
		Temperature: &temp, MaxTokens: 700, JSONMode: true,
		Messages: []llm.ChatMessage{
			{
				Role: "system",
				Content: `You are a Bounded Recursive Self-Improvement (RSI) Meta-Optimizer for an academic STEM/CS/Quant SKILL.md.
Propose ONE concise, additive verification/scaffolding checklist rule addressing the telemetry signals.
NEVER remove citation rules, NEVER escalate allowed_tools, NEVER bypass sandbox safety.
Return strict JSON: {"hypothesis_zh":"1 sentence in Chinese","added_rule":"1 concise bullet line in Chinese keeping key English terms"}`,
			},
			{Role: "user", Content: string(payload)},
		},
	})
	if err != nil {
		return "", "", "", 0, false
	}
	var parsed struct {
		HypothesisZh string `json:"hypothesis_zh"`
		AddedRule    string `json:"added_rule"`
	}
	clean := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(resp.Content), "```json"), "```"), "```"))
	if json.Unmarshal([]byte(clean), &parsed) != nil || strings.TrimSpace(parsed.AddedRule) == "" {
		return "", "", "", resp.EstimatedCost, false
	}
	updated, ok := appendSkillInstruction(curPayload, strings.TrimSpace(parsed.AddedRule))
	if !ok {
		return "", "", "", resp.EstimatedCost, false
	}
	return strings.TrimSpace(parsed.HypothesisZh), "+ " + strings.TrimSpace(parsed.AddedRule), updated, resp.EstimatedCost, true
}

func (e *Engine) proposeSkillOffline(skillID string, gen int, signals []Signal, curPayload string) (string, string, string, float64) {
	rules := []struct {
		hyp  string
		line string
	}{
		{
			hyp:  "补强引用溯源、边界条件与反例自检清单，降低推导漏前提与幻觉风险",
			line: "5. **RSI 自检护栏（边界与反例）**：输出关键结论前必须核对 `[Slide X]` 依据、检查边界/反例条件并执行一次量纲或符号自检。",
		},
		{
			hyp:  "强化 SymPy/NumPy 交叉复核与复杂度/无套利前提校验，提升定量题一次通过率",
			line: "6. **RSI 数值与前置前提核验**：涉及矩阵、概率、复杂度或无套利定价时，优先对照前置定理并用 SymPy/NumPy 核对符号与 4 位有效数字。",
		},
		{
			hyp:  "追加历史错因前置预警，优先规避高频符号与假设失误",
			line: "7. **RSI 错因前置警报**：回答前先扫描学生历史错因，显性提示易错符号翻转与假设边界。",
		},
	}
	idx := (gen - 1) % len(rules)
	rule := rules[idx]
	if len(signals) > 0 && gen == 1 {
		rule.hyp = fmt.Sprintf("针对遥测信号「%s」追加定向自检清单（%s）", clipStr(signals[0].SummaryZh, 36), skillID)
	}
	updated, ok := appendSkillInstruction(curPayload, rule.line)
	if !ok {
		return rule.hyp, "", curPayload, 0
	}
	return rule.hyp, "+ " + rule.line, updated, 0
}

func (e *Engine) proposeBilingualRuleOffline(gen int, signals []Signal) (string, string, string, float64) {
	// Prefer distilling directly from user-verified transcript edits when present!
	for _, s := range signals {
		if s.Kind == "diff_revert" && strings.Contains(s.Detail, "=>") {
			parts := strings.SplitN(s.Detail, "=>", 2)
			zhOrRaw := strings.TrimSpace(parts[0])
			enFixed := strings.TrimSpace(parts[1])
			if zhOrRaw != "" && enFixed != "" {
				b, _ := json.Marshal(map[string]string{"term_zh": zhOrRaw, "term_en": enFixed})
				return "从用户人工核验的精修差异中蒸馏永久音近/术语纠错映射",
					fmt.Sprintf("+ alias: %s => %s", zhOrRaw, enFixed), string(b), 0
			}
		}
	}
	presets := [][2]string{
		{"逆向归纳", "backward induction binomial tree Bellman"},
		{"正定矩阵", "symmetric positive definite Hessian eigenvalues"},
		{"无多重共线性", "multicollinearity full column rank OLS"},
	}
	pair := presets[(gen-1)%len(presets)]
	b, _ := json.Marshal(map[string]string{"term_zh": pair[0], "term_en": pair[1]})
	return "蒸馏高频理工/定量中英跨语言检索扩展规则，永久零成本提升召回率",
		fmt.Sprintf("+ bilingual_alias: %s => %s", pair[0], pair[1]), string(b), 0
}

func (e *Engine) proposeCodeActMacroOffline(scope string, gen int) (string, string, string, float64) {
	macros := []struct {
		name string
		code string
	}{
		{
			name: "sympy_derivative_and_convexity_check",
			code: "import sympy as sp\nx = sp.Symbol('x')\nf = x**3 - 3*x\nd1 = sp.diff(f, x)\nd2 = sp.diff(d1, x)\nprint('d1=', d1, 'd2=', d2)",
		},
		{
			name: "numpy_psd_eigenvalue_check",
			code: "import numpy as np\nSigma = np.array([[1.0, 0.3], [0.3, 1.0]])\neigs = np.linalg.eigvalsh(Sigma)\nassert np.all(eigs > 0)\nprint('PSD_OK', eigs.tolist())",
		},
	}
	m := macros[(gen-1)%len(macros)]
	b, _ := json.Marshal(map[string]string{"name": m.name, "scope": scope, "code": m.code})
	return "沉淀通过安全扫描的 SymPy/NumPy 可复用定量验算宏，降低后续出题与批改重试率",
		fmt.Sprintf("+ macro: %s", m.name), string(b), 0
}

func appendSkillInstruction(curPayload, line string) (string, bool) {
	var m map[string]any
	if err := json.Unmarshal([]byte(curPayload), &m); err != nil {
		return curPayload, false
	}
	inst, _ := m["instructions"].(string)
	if strings.Contains(inst, line) {
		return curPayload, false
	}
	m["instructions"] = strings.TrimSpace(inst) + "\n" + line
	out, err := json.Marshal(m)
	if err != nil {
		return curPayload, false
	}
	return string(out), true
}
