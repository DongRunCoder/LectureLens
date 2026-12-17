package repair

import (
	"math"
	"regexp"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

var tokenPattern = regexp.MustCompile(`[A-Za-z][A-Za-z0-9_\-]{1,}|[\p{Han}]{2,}`)

var stopWords = map[string]struct{}{
	"the": {}, "and": {}, "for": {}, "that": {}, "this": {}, "with": {}, "from": {},
	"are": {}, "was": {}, "were": {}, "have": {}, "has": {}, "had": {}, "not": {},
	"but": {}, "can": {}, "will": {}, "into": {}, "each": {}, "when": {}, "where": {},
	"what": {}, "which": {}, "their": {}, "there": {}, "about": {}, "okay": {}, "like": {},
	"just": {}, "then": {}, "here": {}, "very": {}, "some": {}, "also": {}, "they": {},
}

func tokenize(text string) map[string]int {
	out := make(map[string]int)
	for _, tok := range tokenPattern.FindAllString(strings.ToLower(text), -1) {
		if len(tok) < 3 {
			continue
		}
		if _, isStop := stopWords[tok]; isStop {
			continue
		}
		out[tok]++
	}
	return out
}

// AlignSegmentsToPages maps each transcript segment monotonically onto a slide page
// using dynamic programming combining lexical similarity (slide text + keywords + OCR)
// with a smooth monotonic progression prior.
func AlignSegmentsToPages(segments []repo.TranscriptSegment, pages []repo.DocumentPage) map[string]string {
	result := make(map[string]string, len(segments))
	n := len(segments)
	m := len(pages)
	if n == 0 || m == 0 {
		return result
	}
	if m == 1 {
		for _, seg := range segments {
			result[seg.ID] = pages[0].ID
		}
		return result
	}

	pageTokens := make([]map[string]int, m)
	pageKeywords := make([]map[string]struct{}, m)
	for j, p := range pages {
		pageTokens[j] = tokenize(p.RawText + "\n" + p.EnhancedMarkdown)
		kw := make(map[string]struct{}, len(p.Keywords))
		for _, k := range p.Keywords {
			if kl := strings.ToLower(strings.TrimSpace(k)); kl != "" {
				kw[kl] = struct{}{}
				pageTokens[j][kl] += 2
			}
		}
		pageKeywords[j] = kw
	}

	// Score matrix: score[i][j] = affinity of segment i to slide j.
	score := make([][]float64, n)
	for i, seg := range segments {
		score[i] = make([]float64, m)
		segTokens := tokenize(seg.RawText)
		relSeg := float64(i) / float64(max(1, n-1))
		for j := 0; j < m; j++ {
			relPage := float64(j) / float64(max(1, m-1))
			posPrior := 1.0 - math.Abs(relSeg-relPage)

			var overlap float64
			for tok := range segTokens {
				if cnt, ok := pageTokens[j][tok]; ok {
					w := 1.0 + math.Min(1.0, float64(cnt)*0.25)
					if _, isKw := pageKeywords[j][tok]; isKw {
						w += 1.2
					}
					overlap += w
				}
			}
			lexScore := 0.0
			if len(segTokens) > 0 {
				lexScore = overlap / math.Sqrt(float64(len(segTokens)+2))
			}
			score[i][j] = lexScore*2.4 + posPrior*0.65
		}
	}

	// Monotonic DP: path[i] >= path[i-1].
	dp := make([][]float64, n)
	back := make([][]int, n)
	for i := 0; i < n; i++ {
		dp[i] = make([]float64, m)
		back[i] = make([]int, m)
		for j := 0; j < m; j++ {
			dp[i][j] = -1e18
		}
	}
	for j := 0; j < m; j++ {
		dp[0][j] = score[0][j] - float64(j)*0.08
	}
	for i := 1; i < n; i++ {
		for j := 0; j < m; j++ {
			bestVal := -1e18
			bestPrev := j
			for prev := 0; prev <= j; prev++ {
				jump := j - prev
				penalty := 0.0
				if jump == 1 {
					penalty = 0.04
				} else if jump > 1 {
					penalty = 0.14 * float64(jump)
				}
				cand := dp[i-1][prev] + score[i][j] - penalty
				if cand > bestVal {
					bestVal = cand
					bestPrev = prev
				}
			}
			dp[i][j] = bestVal
			back[i][j] = bestPrev
		}
	}

	bestLast := 0
	for j := 1; j < m; j++ {
		if dp[n-1][j] > dp[n-1][bestLast] {
			bestLast = j
		}
	}
	chosen := make([]int, n)
	chosen[n-1] = bestLast
	for i := n - 1; i > 0; i-- {
		chosen[i-1] = back[i][chosen[i]]
	}
	for i, seg := range segments {
		result[seg.ID] = pages[chosen[i]].ID
	}
	return result
}
