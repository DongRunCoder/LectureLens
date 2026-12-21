package agent

import (
	"context"
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/grounding"
)

const englishNumberWord = `(?:zero|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|thirteen|fourteen|fifteen|sixteen|seventeen|eighteen|nineteen|twenty|thirty|forty|fifty|sixty|seventy|eighty|ninety|hundred|thousand|million|half)`

var (
	mathTokens        = regexp.MustCompile(`(?i)(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:e[+-]?[0-9]{1,2})?|[x()+*/^-]`)
	derivativeEN      = regexp.MustCompile(`(?i)^(?:(?:find|compute|calculate)\s+(?:the\s+)?)?(?:d\s*/\s*dx(?:\s+of)?|(?:first\s+)?derivative\s+of|differentiate)\s*(.+?)(?:\s+at\s+x\s*=\s*(.+))?$`)
	derivativeZH      = regexp.MustCompile(`^求\s*(?:函数\s*)?(.+?)(?:\s*在\s*x\s*=\s*(.+?)\s*时)?\s*的(?:一阶)?导数$`)
	arithmeticIntro   = regexp.MustCompile(`(?i)^(?:(?:calculate|compute|evaluate|what is)\s+|(?:计算|求值|算一下)\s*[:：]?\s*)`)
	mathAction        = regexp.MustCompile(`(?i)\b(?:calculate|compute|evaluate|differentiate|integrate|solve for|derive|prove)\s+|\bfind\s+(?:the\s+)?(?:derivative|integral|antiderivative|determinant|roots?|eigenvalues?)\b|\bd\s*/\s*dx\b|求(?:出|解|值|导|积分)|求.{1,45}(?:导数|积分|概率|极值|特征值|期望|方差)|(?:计算|推导|证明)\s*[:：]|^\s*(?:计算|推导|证明)|(?:等于|答案(?:是|为)|结果(?:是|为)|得出)\s*[-−+]?\s*[0-9零一二两三四五六七八九十百千]|(?:为|是|得)\s*[-−+]?\s*[0-9]|(?:多少|计算结果|最终值)[？?：:]|\b(?:equals|is|gives|yields)\s+[-+−]?[0-9]`)
	mathExpression    = regexp.MustCompile(`(?i)[0-9\p{L})\]}]\s*[=＝±≈≠<>≤≥]|[0-9\p{L})]\s*(?:\^|\*\*|[²³⁴⁵⁶⁷⁸⁹⁰¹])|[0-9)]\s*(?:[+*/×÷]|-\s*)\s*[0-9(]|\bx\s*[+*/-]\s*(?:x\b|[0-9(])|[0-9]\s*\*\s*x\b|\bO\s*\(|[0-9]\s*[%％]|\\(?:frac|sqrt|lim|sum|int)\b`)
	mathTaskWording   = regexp.MustCompile(`(?i)\b(?:what (?:is|are)|find|give|determine)\s+(?:me\s+)?(?:the\s+)?(?:inverse|determinant|derivative|integral|antiderivative|roots?|eigenvalues?|variance|expectation|probability|minimum|maximum|solution)\s+(?:of|for|at)\b|\bhow many\s+(?:degrees?|radians?|solutions?|roots?|eigenvalues?)\b|(?:写出|给出|求|算)(?:.{0,45})(?:逆矩阵|行列式|导数|积分|特征根|特征值|解|最值|极限|答案)|[零〇一二两三四五六七八九十百千万0-9]\s*(?:加|减|乘以?|除以)\s*[零〇一二两三四五六七八九十百千万0-9]`)
	mathAnswerWording = regexp.MustCompile(`(?i)(?:答案|结果|结论|最终值|解为)\s*[:：]|\b(?:answer|result|solution)\s*(?::|is\s)|\b(?:inverse|determinant|derivative|integral|variance|expectation|probability|root|value)\s+is\s+(?:positive|negative|infinite|undefined|the identity matrix)\b`)
	mathChineseValue  = regexp.MustCompile(`(?:^|等于|约为|得出|为|是)\s*[负正+-]?\s*[零〇一二两三四五六七八九十百千万亿]+(?:点[零〇一二三四五六七八九]+)?\s*(?:度|弧度|%|％)?\s*(?:[。！？.!?，,；;]|$)`)
	mathEnglishValue  = regexp.MustCompile(`(?i)(?:^|\b(?:is|equals|gives|yields)\s+)(?:(?:negative|positive|minus|plus|exactly)\s+)?` + englishNumberWord +
		`(?:(?:[- ]+|\s+and\s+)` + englishNumberWord + `)*(?:\s+(?:degrees?|radians?|percent))?\s*(?:[.!?,;]|$)`)
	mathRevealOnly   = regexp.MustCompile(`(?i)^\s*(?:请\s*)?(?:揭晓(?:答案)?|(?:告诉我|给我|给出)(?:这道题的)?(?:答案|结果)|直接揭晓|(?:please\s+)?(?:reveal|show|give)(?:\s+me)?\s+(?:the\s+)?(?:answer|result))[。.!?！？\s]*$`)
	mathConceptQuery = regexp.MustCompile(`(?i)(?:几何意义|直观意义|直觉|有何区别|有什么区别|在概念上|什么是.{1,45}[？?。]?$|是什么意思[？?。]?$)|\bwhat (?:does|do)\b[^?]{1,90}\b(?:represent|mean|describe)\b|^\s*what\s+is\s+(?:an?\s+|meant by\s+)[a-z -]{2,65}[.?!]?\s*$|\b(?:geometric intuition|intuitive meaning|difference between)\b`)
	mathBareNumber   = regexp.MustCompile(`^[-+]?\s*[0-9]+(?:\.[0-9]+)?\s*[%％。.!?！？]?$`)
	mathCharacters   = strings.NewReplacer("−", "-", "－", "-", "＋", "+", "×", "*", "÷", "/", "（", "(", "）", ")", "＝", "=", "**", "^",
		"０", "0", "１", "1", "２", "2", "３", "3", "４", "4", "５", "5", "６", "6", "７", "7", "８", "8", "９", "9")
	superscripts      = regexp.MustCompile(`[⁰¹²³⁴⁵⁶⁷⁸⁹]+`)
	superscriptDigits = strings.NewReplacer("⁰", "0", "¹", "1", "²", "2", "³", "3", "⁴", "4", "⁵", "5",
		"⁶", "6", "⁷", "7", "⁸", "8", "⁹", "9")
)

type mathTerm struct {
	python   string
	variable bool
	degree   int
	size     int
}

type mathParser struct {
	tokens []string
	pos    int
}

// parseMathTerm compiles bounded arithmetic and polynomials into fixed SymPy calls.
// Only numeric literals, x and the operators in this parser can become executable code.
func parseMathTerm(input string) (mathTerm, bool) {
	input = mathCharacters.Replace(strings.TrimSpace(input))
	input = superscripts.ReplaceAllStringFunc(input, func(digits string) string { return "^" + superscriptDigits.Replace(digits) })
	if len(input) == 0 || len(input) > 128 {
		return mathTerm{}, false
	}
	tokens := make([]string, 0, 16)
	end := 0
	for _, span := range mathTokens.FindAllStringIndex(input, -1) {
		if strings.TrimSpace(input[end:span[0]]) != "" {
			return mathTerm{}, false
		}
		tokens = append(tokens, strings.ToLower(input[span[0]:span[1]]))
		end = span[1]
	}
	if len(tokens) == 0 || len(tokens) > 48 || strings.TrimSpace(input[end:]) != "" {
		return mathTerm{}, false
	}
	parser := mathParser{tokens: tokens}
	term, ok := parser.expression(1)
	return term, ok && parser.pos == len(tokens)
}

func (p *mathParser) take() string {
	if p.pos == len(p.tokens) {
		return ""
	}
	token := p.tokens[p.pos]
	p.pos++
	return token
}

func (p *mathParser) primary() (mathTerm, bool) {
	token := p.take()
	switch token {
	case "x":
		return mathTerm{python: "x", variable: true, degree: 1, size: 1}, true
	case "(":
		value, ok := p.expression(1)
		return value, ok && p.take() == ")"
	case "+", "-":
		value, ok := p.expression(3)
		value.python = "(" + token + value.python + ")"
		return value, ok
	case "", ")", "^", "*", "/":
		return mathTerm{}, false
	default:
		size := len(token)
		if _, exponent, found := strings.Cut(token, "e"); found {
			n, _ := strconv.Atoi(exponent)
			size += max(n, -n)
		}
		return mathTerm{python: "sp.Rational(" + strconv.Quote(token) + ")", size: size}, len(token) <= 32
	}
}

func mathPrecedence(token string) int {
	switch token {
	case "+", "-":
		return 1
	case "*", "/":
		return 2
	case "^":
		return 3
	default:
		return 0
	}
}

func (p *mathParser) expression(minimum int) (mathTerm, bool) {
	left, ok := p.primary()
	for ok && p.pos < len(p.tokens) {
		op := p.tokens[p.pos]
		precedence := mathPrecedence(op)
		if precedence < minimum {
			break
		}
		p.pos++
		if op == "^" {
			exponent, err := strconv.Atoi(p.take())
			if err != nil || exponent < 1 || exponent > 12 || left.degree*exponent > 24 ||
				left.size*exponent > 1024 ||
				(p.pos < len(p.tokens) && p.tokens[p.pos] == "^") {
				return mathTerm{}, false
			}
			left.python = "(" + left.python + " ** " + strconv.Itoa(exponent) + ")"
			left.degree *= exponent
			left.size *= exponent
			continue
		}
		right, valid := p.expression(precedence + 1)
		// Reject symbolic denominators. Cancellation can erase excluded points of a function.
		if !valid || (op == "/" && right.variable) {
			return mathTerm{}, false
		}
		degree := max(left.degree, right.degree)
		if op == "*" {
			degree = left.degree + right.degree
		}
		left = mathTerm{
			python:   "(" + left.python + " " + op + " " + right.python + ")",
			variable: left.variable || right.variable, degree: degree, size: left.size + right.size + 1,
		}
		ok = degree <= 24 && left.size <= 1024
	}
	return left, ok
}

type trustedCalculation struct {
	term       mathTerm
	derivative bool
	point      mathTerm
}

func parseCalculationQuestion(question string) (trustedCalculation, bool) {
	q := mathCharacters.Replace(strings.TrimRight(strings.TrimSpace(question), "?？.。"))
	for _, pattern := range []*regexp.Regexp{derivativeEN, derivativeZH} {
		if parts := pattern.FindStringSubmatch(q); parts != nil {
			term, ok := parseMathTerm(parts[1])
			if !ok {
				return trustedCalculation{}, false
			}
			var point mathTerm
			if parts[2] != "" {
				point, ok = parseMathTerm(parts[2])
				if !ok || point.variable {
					return trustedCalculation{}, false
				}
			}
			return trustedCalculation{term: term, derivative: true, point: point}, true
		}
	}
	expr := arithmeticIntro.ReplaceAllString(q, "")
	term, ok := parseMathTerm(expr)
	return trustedCalculation{term: term}, ok && !term.variable && (q != expr || strings.ContainsAny(expr, "+*/^-²³⁴⁵⁶⁷⁸⁹"))
}

func (c trustedCalculation) python() string {
	code := "import json\nimport sympy as sp\nx = sp.Symbol('x', real=True)\nvalue = " + c.term.python + "\n"
	if c.derivative {
		code += "value = sp.diff(value, x)\n"
		if c.point.python != "" {
			code += "value = value.subs(x, " + c.point.python + ")\n"
		}
	}
	return code + "value = sp.expand(value)\n"
}

func runMathCheck(ctx context.Context, sandbox SandboxRunner, code string) SandboxResult {
	if sandbox == nil {
		return SandboxResult{ErrorCode: "sandbox_unavailable"}
	}
	localCtx, cancel := context.WithTimeout(ctx, SandboxExecutionTimeout+3*time.Second)
	defer cancel()
	res, err := sandbox.ExecutePython(localCtx, code)
	if err != nil {
		return SandboxResult{ErrorCode: "worker_error"}
	}
	return res
}

func calculateWithWorker(ctx context.Context, sandbox SandboxRunner, calculation trustedCalculation) (string, bool) {
	result := runMathCheck(ctx, sandbox, calculation.python()+
		"if value.has(sp.zoo, sp.nan, sp.oo, -sp.oo):\n    raise ArithmeticError('undefined result')\n"+
		"print(json.dumps({'result': str(value)}))")
	var parsed struct {
		Result string `json:"result"`
	}
	if !result.Passed || json.Unmarshal([]byte(result.Stdout), &parsed) != nil {
		return "", false
	}
	_, ok := parseMathTerm(parsed.Result)
	return parsed.Result, ok
}

func compareMathWithWorker(ctx context.Context, sandbox SandboxRunner, calculation trustedCalculation, reference mathTerm, tolerance float64) (SandboxResult, bool, bool) {
	code := calculation.python() + "reference = " + reference.python + "\n" +
		"if value.has(sp.zoo, sp.nan, sp.oo, -sp.oo) or reference.has(sp.zoo, sp.nan, sp.oo, -sp.oo):\n    raise ArithmeticError('undefined expression')\n" +
		"difference = sp.expand(value - reference)\nmatched = difference == 0\n"
	if tolerance > 0 && !math.IsNaN(tolerance) && !math.IsInf(tolerance, 0) {
		code += "if not matched and difference.is_number:\n    matched = bool(abs(difference) <= " + strconv.FormatFloat(tolerance, 'g', -1, 64) + ")\n"
	}
	code += "print(json.dumps({'matched': matched, 'result': str(value)}))"
	result := runMathCheck(ctx, sandbox, code)
	var parsed struct {
		Matched *bool  `json:"matched"`
		Result  string `json:"result"`
	}
	if !result.Passed || json.Unmarshal([]byte(result.Stdout), &parsed) != nil || parsed.Matched == nil {
		return result, false, false
	}
	_, ok := parseMathTerm(parsed.Result)
	return result, *parsed.Matched && ok, ok
}

// Compute reuses the trusted question parser. Model-supplied Python is never executed.
func Compute(ctx context.Context, s SandboxRunner, q string) (string, bool) {
	c, ok := parseCalculationQuestion(q)
	if !ok {
		return "", false
	}
	return calculateWithWorker(ctx, s, c)
}
func IsScalarExpression(text string) bool { _, ok := parseMathTerm(strings.TrimSpace(text)); return ok }

// RequiresCalculation prevents a quantitative prompt from bypassing CodeAct by changing the question type.
func RequiresCalculation(text string) bool {
	_, ok := parseCalculationQuestion(text)
	return ok || requiresMathVerification(text)
}

func requiresMathVerification(text string) bool {
	for _, label := range grounding.InlineCitations(text) {
		text = strings.ReplaceAll(text, label, "")
	}
	text = mathCharacters.Replace(strings.Trim(strings.TrimSpace(text), "`*_$ "))
	return mathAction.MatchString(text) || mathExpression.MatchString(text) || mathTaskWording.MatchString(text) ||
		mathAnswerWording.MatchString(text) || mathBareNumber.MatchString(text) || mathChineseValue.MatchString(text) ||
		mathEnglishValue.MatchString(text)
}

// tutorMathQuestion classifies student intent before any model call. A bare
// request to reveal can reuse the immediately preceding student's exact problem.
// Other follow-ups may introduce corrections, so they need a new full problem
// before the Worker can execute a trusted calculation.
func tutorMathQuestion(message string, history tutorPromptHistory, fullAnswer bool) (*trustedCalculation, bool) {
	if calculation, ok := parseCalculationQuestion(message); ok {
		return &calculation, true
	}
	revealOnly := mathRevealOnly.MatchString(message)
	if !revealOnly {
		if requiresMathVerification(message) {
			return nil, true
		}
		if mathConceptQuery.MatchString(message) {
			return nil, false
		}
	}
	for i := len(history.recent) - 1; i >= 0; i-- {
		turn := history.recent[i]
		if turn.Role != "user" {
			continue
		}
		calculation, ok := parseCalculationQuestion(turn.Content)
		if revealOnly {
			if ok {
				return &calculation, true
			}
			return nil, true
		}
		if ok || requiresMathVerification(turn.Content) {
			return nil, true
		}
	}
	return nil, fullAnswer || revealOnly || requiresMathVerification(history.opening)
}
