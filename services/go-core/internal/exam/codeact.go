package exam

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
)

const (
	codeActMatched       = "matched"
	codeActMismatched    = "mismatched"
	codeActUnavailable   = "unavailable"
	codeActNotApplicable = "not_applicable"
)

var (
	scalarExpression = regexp.MustCompile(`^[0-9eE.()+*/ \t-]+$`)
	scalarDecimal    = regexp.MustCompile(`^(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]{1,2})?$`)
	finalAnswerLabel = regexp.MustCompile(`(?i)^(?:final answer|answer|最终答案|答案)[ \t]*[:：][ \t]*`)

	exactFinalAnswerRule = regexp.MustCompile(`(?i)\bonly (?:the )?exact (?:final )?(?:scalar|answer|value|number|result) (?:gets|earns|receives|counts|(?:is|will be) (?:accepted|graded|scored))\b` +
		`|\b(?:give|provide|submit|enter|write|state) only (?:the )?(?:(?:exact|final|dimensionless) ){1,3}(?:scalar|answer|value|number|result)\b` +
		`|\b(?:final|exact) (?:answer|value|number|result) only\b|\bno (?:partial|method|step) credit\b` +
		`|(?:只按|仅按)(?:精确的?)?(?:最终)?(?:答案|数值|结果)(?:评分|计分)|(?:只|仅)(?:需)?(?:填写|填|写|给出)(?:精确的?)?最终(?:答案|数值|结果)|不(?:给|计|设)(?:步骤|过程|部分)分`)

	strictPrecisionRule     = regexp.MustCompile(`(?i)\b(?:no (?:rounding|tolerance|approximation)|do not (?:round|approximate|use (?:a )?tolerance)|exact (?:answer|value|result) (?:is )?required)\b|不(?:得|允许|接受)(?:近似|四舍五入|误差)|必须精确`)
	flexibleFinalAnswerRule = regexp.MustCompile(`(?i)\b(?:round(?:ed|ing)?|approximat(?:e(?:ly)?|ion)|tolerances?|decimal places?|significant (?:figures?|digits?))\b` +
		`|\b(?:partial|method|step|process) (?:credit|points?|marks?)\b|\bshow (?:your|the) (?:work|working|steps|reasoning)\b` +
		`|\b(?:include|give|state|specify) (?:the )?(?:correct |appropriate )?units\b|\bunits (?:are )?required\b` +
		`|取整|保留.{0,5}(?:小数|有效数字)|四舍五入|近似|容差|误差范围|(?:步骤|过程|部分)分|(?:说明|写出|列出)(?:解题|推导|计算)?(?:过程|步骤)|(?:注明|标明|写出)单位`)
)

func isExactFinalAnswerRubric(question *MockQuestion, rubric *MockRubric) bool {
	if question.QuestionType != "calculation" || rubric == nil {
		return false
	}
	// Earlier papers stored the requirement in the question or grading instructions.
	// An explicit partial-credit, rounding, or units requirement takes precedence.
	description := question.PromptEn + "\n" + question.PromptZh + "\n" + strings.Join(rubric.StepsBilingual, "\n")
	if strictPrecisionRule.MatchString(description) {
		return true
	}
	if flexibleFinalAnswerRule.MatchString(exactFinalAnswerRule.ReplaceAllString(description, "")) {
		return false
	}
	return rubric.ExactFinalAnswer || exactFinalAnswerRule.MatchString(description)
}

func exactAnswerScore(status string) int {
	if status == codeActMatched {
		return 100
	}
	return 0
}

func exactAnswerFeedback(status string) (feedback, errorPattern string) {
	if status == codeActMatched {
		return "CodeAct 验算确认提交的最终数值与参考答案一致。", ""
	}
	return "CodeAct 验算确认提交的最终数值与参考答案不一致，本题只按精确的最终答案计分。", "最终数值与参考答案不一致"
}

// WithGradingSandbox uses the normal local Worker for the optional arithmetic check.
func (e *Engine) WithGradingSandbox(sandbox agent.SandboxRunner) *Engine {
	configured := *e
	configured.gradingSandbox = sandbox
	return &configured
}

func (e *Engine) verifyGradingArithmetic(ctx context.Context, question *MockQuestion, rubric *MockRubric, answer string) string {
	if question.QuestionType != "calculation" || rubric == nil {
		return codeActNotApplicable
	}
	expected, unit, ok := finalScalar(rubric.AnswerSummary)
	if !ok {
		return codeActNotApplicable
	}
	answer = strings.TrimSpace(answer)
	if lastBreak := strings.LastIndexByte(answer, '\n'); lastBreak >= 0 {
		final := strings.TrimSpace(answer[lastBreak+1:])
		if !finalAnswerLabel.MatchString(final) {
			for _, line := range strings.Split(answer[:lastBreak], "\n") {
				line = strings.TrimSpace(line)
				if _, _, valid := finalScalar(line); valid || finalAnswerLabel.MatchString(line) {
					return codeActNotApplicable
				}
			}
		}
		answer = final
	}
	submitted, submittedUnit, ok := finalScalar(finalAnswerLabel.ReplaceAllString(answer, ""))
	if !ok || unit != submittedUnit {
		return codeActNotApplicable
	}
	if e.gradingSandbox == nil {
		return codeActUnavailable
	}

	// Only AST-derived decimal literals and fixed arithmetic operators enter this script.
	// Exact fractions avoid floating-point roundoff; the rubric determines any rounding allowance.
	comparison := expected + " == " + submitted
	if tol := absoluteTolerance(rubric); tol != "" && !isExactFinalAnswerRubric(question, rubric) {
		comparison = "-" + tol + " <= (" + expected + " - " + submitted + ") <= " + tol
	}
	code := "from fractions import Fraction\nimport json\n" +
		"print(json.dumps({\"matched\": " + comparison + "}))"
	// Allow for Worker scheduling, process startup, and the response around sandbox execution.
	localCtx, cancel := context.WithTimeout(ctx, agent.SandboxExecutionTimeout+3*time.Second)
	defer cancel()
	result, err := e.gradingSandbox.ExecutePython(localCtx, code)
	var verdict struct {
		Matched *bool `json:"matched"`
	}
	if err != nil || !result.Passed || json.Unmarshal([]byte(result.Stdout), &verdict) != nil || verdict.Matched == nil {
		return codeActUnavailable
	}
	if *verdict.Matched {
		return codeActMatched
	}
	return codeActMismatched
}

var (
	latexFraction = regexp.MustCompile(`^([+-]?)\\frac\{([+-]?[0-9]{1,32})\}\{([+-]?[0-9]{1,32})\}$`)
	scalarSuffix  = regexp.MustCompile(`(?:\\?%|％|mm|cm|km|m/s²|m/s|m|kg|mg|g|ms|s|min|h|kHz|Hz|N|J|W|V|A|Pa|K|°C|米|秒|千克)$`)
	// Deliberately accept only an explicit, positive absolute bound. Relative
	// errors, generic rounding instructions and conflicting rules stay rubric-only.
	absoluteRule = regexp.MustCompile(`(?i)^(?:accept (?:values|answers) within (?:a )?(?:absolute )?tolerance of |(?:absolute )?tolerance[:： ]+|(?:允许)?(?:绝对)?容差[为：: ]*)([0-9]{1,8}(?:\.[0-9]{1,12})?)[.。]?$`)
)

func absoluteTolerance(r *MockRubric) string {
	if r == nil || len(r.StepsBilingual) != 1 {
		return ""
	}
	m := absoluteRule.FindStringSubmatch(strings.TrimSpace(r.StepsBilingual[0]))
	if m == nil || strings.Trim(m[1], "0.") == "" {
		return ""
	}
	v, _ := compileScalar(m[1])
	return v
}
func finalScalar(raw string) (string, string, bool) {
	x := strings.TrimSpace(raw)
	if len(x) > 128 {
		return "", "", false
	}
	if len(x) > 2 && x[0] == '$' && x[len(x)-1] == '$' {
		x = strings.TrimSpace(x[1 : len(x)-1])
	}
	unit := scalarSuffix.FindString(x)
	x = strings.TrimSpace(strings.TrimSuffix(x, unit))
	percent := strings.HasSuffix(unit, "%") || unit == "％"
	if m := latexFraction.FindStringSubmatch(x); m != nil {
		x = m[1] + "(" + m[2] + "/" + m[3] + ")"
	} else if percent && !scalarDecimal.MatchString(strings.TrimPrefix(strings.TrimPrefix(x, "-"), "+")) {
		return "", "", false
	}
	value, ok := compileScalar(x)
	if ok && percent {
		return "(" + value + ` / Fraction("100"))`, "", true
	}
	return value, unit, ok
}

func compileScalar(expression string) (string, bool) {
	expression = strings.TrimSpace(expression)
	if len(expression) > 128 || !scalarExpression.MatchString(expression) ||
		strings.Contains(expression, "/*") || strings.Contains(expression, "//") {
		return "", false
	}
	parsed, err := parser.ParseExpr(expression)
	if err != nil {
		return "", false
	}
	return scalarPython(parsed)
}

func scalarPython(node ast.Expr) (string, bool) {
	switch term := node.(type) {
	case *ast.BasicLit:
		if !scalarDecimal.MatchString(term.Value) {
			return "", false
		}
		return "Fraction(" + strconv.Quote(term.Value) + ")", true
	case *ast.ParenExpr:
		return scalarPython(term.X)
	case *ast.UnaryExpr:
		if term.Op == token.ADD || term.Op == token.SUB {
			value, ok := scalarPython(term.X)
			return "(" + term.Op.String() + value + ")", ok
		}
	case *ast.BinaryExpr:
		switch term.Op {
		case token.ADD, token.SUB, token.MUL, token.QUO:
			left, leftOK := scalarPython(term.X)
			right, rightOK := scalarPython(term.Y)
			return "(" + left + " " + term.Op.String() + " " + right + ")", leftOK && rightOK
		}
	}
	return "", false
}
