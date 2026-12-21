package repair

import (
	"encoding/json"
	"math"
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

	conf := modelConfidence
	if conf <= 0 || conf > 1 {
		conf = math.Max(0.4, 1.0-ratio)
	}
	lengthExpanded := len(rawTrim) > 10 && float64(len(candTrim)) > float64(len(rawTrim))*MaxLengthExpansion
	needsReview := ratio > MaxSafeEditRatio || conf < MinSafeConfidence || lengthExpanded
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
		diffs = append(diffs, DiffItem{
			From:   "Diff Guard 提示",
			To:     "建议人工复核",
			Reason: "改动幅度较大或置信度偏低，已保留原始 ASR 文本支持一键还原",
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
