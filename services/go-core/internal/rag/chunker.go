package rag

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Protected spans are indivisible even if one equation exceeds the soft budget.
var protectedBlock = regexp.MustCompile("(?ms)\x60\x60\x60.*?(?:\x60\x60\x60|\\z)|~~~.*?(?:~~~|\\z)|\\$\\$.*?(?:\\$\\$|\\z)|^[^\\n]*\\|[^\\n]*\\n[ \\t:|-]*-[ \\t:|-]*\\|[ \\t:|-]*-[ \\t:|-]*(?:\\r?\\n[^\\n]*\\|[^\\n]*)*|(?:^[ \\t]*\\|[^\\n]+(?:\\n|\\z))+")

func sectionTitle(text string) string {
	first, _, ok := strings.Cut(strings.TrimSpace(text), "\n")
	if !ok || len([]rune(first)) > 96 || strings.Contains(first, "$$") || strings.Contains(first, "|") || strings.HasPrefix(first, "~~~") || strings.HasPrefix(first, "\x60") || strings.HasSuffix(first, ".") {
		return ""
	}
	return first
}

func splitEmbeddingPassages(text string, limit int) []string {
	if utf8.RuneCountInString(text) <= limit {
		return []string{text}
	}
	prefix := sectionTitle(text)
	if prefix != "" && len([]rune(prefix)) < limit/3 {
		prefix += "\n"
		text = strings.TrimPrefix(text, prefix)
		limit -= utf8.RuneCountInString(prefix)
	} else {
		prefix = ""
	}
	runes := []rune(text)
	// Map interior split positions to their enclosing block, in one linear pass.
	type span struct{ left, right int }
	protected := map[int]span{}
	b, r := 0, 0
	for _, loc := range protectedBlock.FindAllStringIndex(text, -1) {
		left := r + utf8.RuneCountInString(text[b:loc[0]])
		r = left + utf8.RuneCountInString(text[loc[0]:loc[1]])
		b = loc[1]
		for i := left + 1; i < r; i++ {
			protected[i] = span{left, r}
		}
	}
	var parts []string
	overlap := limit * 15 / 100
	for start := 0; start < len(runes); {
		end := min(len(runes), start+limit)
		if end < len(runes) {
			if block, ok := protected[end]; ok {
				if block.left > start {
					end = block.left
				} else {
					end = block.right
				}
			} else {
				for _, bounds := range []string{"\n", "。！？.!?", " \t"} {
					found := false
					for cut := end; cut > start+limit*2/3; cut-- {
						if _, locked := protected[cut]; !locked && strings.ContainsRune(bounds, runes[cut-1]) {
							end = cut
							found = true
							break
						}
					}
					if found {
						break
					}
				}
			}
		}
		if part := strings.TrimSpace(string(runes[start:end])); part != "" {
			parts = append(parts, prefix+part)
		}
		if end == len(runes) {
			break
		}
		next := end - overlap
		if block, ok := protected[next]; ok {
			next = block.right
		}
		if _, locked := protected[min(len(runes), end+1)]; locked || next <= start || end-start <= 2*overlap {
			next = end
		}
		start = next
	}
	return parts
}

func groupTranscriptWindows(input []indexCandidate) []indexCandidate {
	var out []indexCandidate
	for i := 0; i < len(input); {
		c := input[i]
		i++
		if c.SourceType == "transcript" {
			ids := []string{c.SourceID}
			for i < len(input) {
				n := input[i]
				if n.LectureID != c.LectureID || n.SlideID != c.SlideID || n.EndMS-c.TimestampMS > 90000 || n.TimestampMS-c.EndMS > 15000 {
					break
				}
				if c.EndMS-c.TimestampMS >= 60000 && strings.ContainsRune(".?!。？！", []rune(c.Text)[utf8.RuneCountInString(c.Text)-1]) {
					break
				}
				c.Text += "\n" + n.Text
				ids = append(ids, n.SourceID)
				c.EndMS = max(c.EndMS, n.EndMS)
				i++
			}
			data, _ := json.Marshal(ids)
			c.SegmentIDs = string(data)
		} else {
			c.SegmentIDs = "[]"
			c.Section = sectionTitle(c.Text)
		}
		c.Hash = contentHash(c.Text)
		out = append(out, c)
	}
	return out
}
