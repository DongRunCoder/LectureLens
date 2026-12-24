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
	"is": {}, "or": {}, "on": {}, "it": {}, "so": {}, "in": {}, "we": {}, "of": {}, "to": {}, "as": {}, "at": {}, "by": {}, "be": {}, "an": {}, "if": {}, "do": {}, "my": {}, "just": {}, "then": {}, "here": {}, "very": {}, "some": {}, "also": {}, "they": {},
}

func tokenize(text string) map[string]int {
	out := make(map[string]int)
	for _, tok := range tokenPattern.FindAllString(strings.ToLower(text), -1) {
		if len(tok) < 2 {
			continue
		}
		if _, isStop := stopWords[tok]; isStop {
			continue
		}
		out[tok]++
	}
	return out
}

// Prefer the current neighborhood, but allow an explicit return to a
// distinctive earlier topic. Silence and unrelated speech do not advance it.
func AlignSegmentsToPages(segments []repo.TranscriptSegment, pages []repo.DocumentPage) map[string]string {
	result := make(map[string]string)
	frequencies := map[string]int{}
	tokens := make([]map[string]int, len(pages))
	for j, p := range pages {
		tokens[j] = tokenize(p.RawText + " " + p.CleanText + " " + p.EnhancedMarkdown + " " + strings.Join(p.Keywords, " "))
		for word := range tokens[j] {
			frequencies[word]++
		}
	}
	anchor := 0
	for _, seg := range segments {
		text := seg.RawText
		if seg.IsUserVerified && seg.RepairedText != "" {
			text = seg.RepairedText
		}
		words := tokenize(text)
		best, score := -1, 0.0
		for j, page := range tokens {
			overlap, distinct := 0.0, 0
			for word := range words {
				if page[word] == 0 {
					continue
				}
				if frequencies[word] == 1 {
					distinct++
				}
				overlap += 1 / math.Sqrt(float64(frequencies[word]))
			}
			if overlap == 0 || distinct == 0 && overlap < .65 {
				continue
			}
			distance := math.Abs(float64(j - anchor))
			if j < anchor-4 || j > anchor+8 {
				if distinct == 0 || distance > 24 && distinct < 2 {
					continue
				}
			}
			affinity := overlap/math.Sqrt(float64(len(words))) - min(.25, distance*.02)
			if affinity > score+1e-8 {
				score = affinity
				best = j
			}
		}
		if best >= 0 && score >= .16 {
			result[seg.ID] = pages[best].ID
			anchor = best
		}
	}
	return result
}
