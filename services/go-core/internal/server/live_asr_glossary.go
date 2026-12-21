package server

import (
	"sort"
	"strings"
	"unicode"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func containsHan(text string) bool {
	return strings.ContainsFunc(text, func(r rune) bool { return unicode.Is(unicode.Han, r) })
}

func bailianHotwords(terms []repo.GlossaryTerm) []asr.BailianHotword {
	entries := make([]asr.BailianHotword, 0, 2*len(terms))
	seen := make(map[string]bool)
	for _, term := range terms {
		for _, name := range []string{term.TermEn, term.TermZh} {
			name = strings.Join(strings.Fields(name), " ")
			key := strings.ToLower(name)
			if name == "" || seen[key] {
				continue
			}
			lang := "en"
			if containsHan(name) {
				lang = "zh"
			}
			if len(strings.Fields(name)) > 7 || (lang == "zh" && len([]rune(name)) > 15) {
				continue
			}
			seen[key] = true
			entries = append(entries, asr.BailianHotword{Text: name, Lang: lang, Weight: 4})
			if len(entries) == 2000 {
				return entries
			}
		}
	}
	return entries
}

type glossaryReplacement struct {
	from, to []rune
	han      bool
}

func glossaryCorrection(terms []repo.GlossaryTerm) func(string) string {
	aliases := make(map[string]string)
	add := func(from, to string) {
		from, to = strings.ToLower(strings.TrimSpace(from)), strings.TrimSpace(to)
		if from == "" || to == "" {
			return
		}
		if prior, exists := aliases[from]; exists && prior != to {
			// Leave conflicting aliases alone, including a field that names one
			// course term but aliases another.
			aliases[from] = ""
		} else {
			aliases[from] = to
		}
	}
	for _, term := range terms {
		add(term.TermEn, term.TermEn)
		add(term.TermZh, term.TermZh)
		for _, alias := range strings.FieldsFunc(term.PhoneticHint, func(r rune) bool { return r == '|' || r == '\n' || r == '\r' }) {
			target := term.TermEn
			if containsHan(alias) && term.TermZh != "" {
				target = term.TermZh
			}
			add(alias, target)
		}
	}
	byFirst := make(map[rune][]glossaryReplacement)
	for alias, canonical := range aliases {
		if canonical == "" {
			continue
		}
		from := []rune(alias)
		han := containsHan(alias)
		if han && len(from) < 2 {
			continue
		}
		byFirst[from[0]] = append(byFirst[from[0]], glossaryReplacement{from: from, to: []rune(canonical), han: han})
	}
	for first := range byFirst {
		sort.Slice(byFirst[first], func(i, j int) bool { return len(byFirst[first][i].from) > len(byFirst[first][j].from) })
	}
	return func(text string) string {
		original := []rune(text)
		lower := make([]rune, len(original))
		for i, r := range original {
			lower[i] = unicode.ToLower(r)
		}
		var out strings.Builder
		out.Grow(len(text))
		for i := 0; i < len(original); {
			replaced := false
			for _, candidate := range byFirst[lower[i]] {
				end := i + len(candidate.from)
				if end > len(original) || !matchesGlossaryAlias(lower, i, end, candidate) {
					continue
				}
				out.WriteString(string(candidate.to))
				i, replaced = end, true
				break
			}
			if !replaced {
				out.WriteRune(original[i])
				i++
			}
		}
		return out.String()
	}
}

func matchesGlossaryAlias(text []rune, start, end int, candidate glossaryReplacement) bool {
	if !candidate.han && ((start > 0 && alphabeticBoundary(text[start-1])) || (end < len(text) && alphabeticBoundary(text[end]))) {
		return false
	}
	for offset, char := range candidate.from {
		if text[start+offset] != char {
			return false
		}
	}
	return true
}

func alphabeticBoundary(r rune) bool {
	return r == '_' || unicode.IsDigit(r) || (unicode.IsLetter(r) && !unicode.Is(unicode.Han, r))
}
