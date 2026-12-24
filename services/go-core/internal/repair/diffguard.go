package repair

import (
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

const (
	MaxSafeEditRatio   = 0.45
	MinSafeConfidence  = repo.MinSafeRepairConfidence
	MaxLengthExpansion = 1.80
)

type DiffItem struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason"`
}

type GuardResult struct {
	RepairedText string     `json:"repaired_text"`
	Diffs        []DiffItem `json:"diffs"`
	DiffJSON     string     `json:"diff_json"`
	EditRatio    float64    `json:"edit_ratio"`
	Confidence   float64    `json:"confidence"`
	NeedsReview  bool       `json:"needs_review"`
}

var notation = strings.NewReplacer("−", "-", "≤", "<=", "≥", ">=", "≠", "!=", "＝", "=", "＜", "<", "＞", ">", "％", "%", "’", "'",
	`\leq`, "<=", `\geq`, ">=", `\neq`, "!=", `\le`, "<=", `\ge`, ">=")
var semanticLex = regexp.MustCompile(`(?:[0-9]{1,3}(?:,[0-9]{3})+|[0-9]+)(?:\.[0-9]+)?(?:e[+-]?[0-9]+)?%?|\.[0-9]+(?:e[+-]?[0-9]+)?%?|<=|>=|==|!=|[><=+%±^*/-]|[a-z]+(?:'[a-z]+)?|[\p{Han}]|[^\s]`)
var criticalWord = regexp.MustCompile(`^(?:[<>!=+%±^*/-]+|not|no|never|none|without|cannot|non|[a-z]+n't|(?:min|max)(?:imum|ima|imi[sz](?:e|es|ing|ed|ation))?|argmin|argmax|positive|negative|increase|decrease|increasing|decreasing|larger|greater|smaller|less|least|most|lower|higher|above|below|plus|minus|true|false|zero|[不非无否正负增减大小升降])$`)

// Canonical decimal digits and exponent. Avoid binary rounding and unbounded powers.
func decimalToken(token string) string {
	suffix := ""
	if strings.HasSuffix(token, "%") {
		suffix = "%"
		token = strings.TrimSuffix(token, "%")
	}
	mantissa, exponent, _ := strings.Cut(token, "e")
	shift := 0
	if exponent != "" {
		value, err := strconv.ParseInt(exponent, 10, 32)
		if err != nil {
			return token + suffix
		}
		shift = int(value)
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(strings.ReplaceAll(whole, ",", "")+fraction, "0")
	if digits == "" {
		return "0" + suffix
	}
	trimmed := strings.TrimRight(digits, "0")
	return trimmed + "e" + strconv.Itoa(shift-len(fraction)+len(digits)-len(trimmed)) + suffix
}

func criticalTokens(text string) ([]string, []string) {
	tokens := semanticLex.FindAllString(notation.Replace(strings.ToLower(text)), -1)
	var critical []string
	for i, token := range tokens {
		if token[0] >= '0' && token[0] <= '9' || token[0] == '.' && len(token) > 1 {
			tokens[i] = decimalToken(token)
			critical = append(critical, tokens[i])
		} else if criticalWord.MatchString(token) {
			critical = append(critical, token)
			// Moving a negation can invert a different predicate without changing its count.
			if i+1 < len(tokens) && (token == "not" || token == "no" || token == "不" || strings.HasSuffix(token, "n't")) {
				critical = append(critical, tokens[i+1])
			}
		}
	}
	return tokens, critical
}

func normalizeWords(s string) []string {
	fields := strings.Fields(s)
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		cleaned := strings.Trim(strings.ToLower(f), ".,;:!?\"'()[]{}")
		if cleaned != "" {
			out = append(out, cleaned)
		}
	}
	return out
}

func wordLevenshtein(a, b []string) int {
	n, m := len(a), len(b)
	if n == 0 {
		return m
	}
	if m == 0 {
		return n
	}
	prev := make([]int, m+1)
	curr := make([]int, m+1)
	for j := 0; j <= m; j++ {
		prev[j] = j
	}
	for i := 1; i <= n; i++ {
		curr[0] = i
		for j := 1; j <= m; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			curr[j] = min(del, min(ins, sub))
		}
		prev, curr = curr, prev
	}
	return prev[m]
}

// EvaluateRepair enforces the anti-hallucination Diff Guard:
//   - Never overwrites raw_text.
//   - Rejects empty candidates cleanly.
//   - Flags edits with editRatio > 0.45, length expansion > 1.8x, or model confidence < 0.70
//     as NeedsReview (yellow warning in UI, capped confidence <= 0.65).
func EvaluateRepair(rawText, candidate string, modelConfidence float64, modelDiffs []DiffItem) GuardResult {
	rawTrim := strings.TrimSpace(rawText)
	candTrim := strings.TrimSpace(candidate)
	if candTrim == "" || candTrim == rawTrim {
		return GuardResult{
			RepairedText: "",
			Diffs:        []DiffItem{},
			DiffJSON:     "[]",
			EditRatio:    0,
			Confidence:   1.0,
			NeedsReview:  false,
		}
	}

	rawWords := normalizeWords(rawTrim)
	candWords := normalizeWords(candTrim)
	denom := max(1, max(len(rawWords), len(candWords)))
	dist := wordLevenshtein(rawWords, candWords)
	ratio := float64(dist) / float64(denom)

	left, important := criticalTokens(rawTrim)
	right, proposed := criticalTokens(candTrim)
	changed := !slices.Equal(important, proposed)
	equivalent := slices.Equal(left, right)
	if equivalent {
		ratio = 0
	}
	conf := modelConfidence
	if math.IsNaN(conf) || conf <= 0 || conf > 1 {
		conf = math.Max(0.4, 1.0-ratio)
	}
	lengthExpanded := len(rawTrim) > 10 && float64(len(candTrim)) > float64(len(rawTrim))*MaxLengthExpansion
	needsReview := changed || ratio > MaxSafeEditRatio || conf < MinSafeConfidence || lengthExpanded && !equivalent
	if needsReview {
		conf = math.Min(conf, 0.65)
	}

	diffs := make([]DiffItem, 0, len(modelDiffs)+1)
	for _, d := range modelDiffs {
		if strings.TrimSpace(d.From) != "" || strings.TrimSpace(d.To) != "" {
			reason := strings.TrimSpace(d.Reason)
			if reason == "" {
				reason = "结合当前页 PPT 术语修正口语误识别"
			}
			diffs = append(diffs, DiffItem{From: strings.TrimSpace(d.From), To: strings.TrimSpace(d.To), Reason: reason})
		}
	}
	if len(diffs) == 0 && dist > 0 {
		diffs = append(diffs, DiffItem{From: rawTrim, To: candTrim, Reason: "结合 PPT 语境修正语音转写"})
	}
	if needsReview {
		reason := "改动幅度较大或置信度偏低，已保留原始 ASR 文本支持一键还原"
		if changed {
			reason = "否定、极值、方向、比较符号或数值顺序有变化，请核对原文。"
		}
		diffs = append(diffs, DiffItem{
			From:   "Diff Guard 提示",
			To:     "建议人工复核",
			Reason: reason,
		})
	}
	diffBytes, _ := json.Marshal(diffs)
	return GuardResult{
		RepairedText: candTrim,
		Diffs:        diffs,
		DiffJSON:     string(diffBytes),
		EditRatio:    ratio,
		Confidence:   math.Round(conf*100) / 100,
		NeedsReview:  needsReview,
	}
}
