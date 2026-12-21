package memory

import (
	"cmp"
	"context"
	"database/sql"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// RecallForTurn selects memory for the model prompt. Recall remains the scoped
// listing used by memory management and MCP.
func (c *CognitiveStore) RecallForTurn(ctx context.Context, courseID, topic, message string, aliases []string, limit int) ([]MemoryItem, error) {
	if limit <= 0 || limit > 30 {
		limit = 6
	}
	weights := make(map[string]int)
	addTerms := func(text string, weight int) {
		for term := range recallTerms(text) {
			weights[term] = max(weights[term], weight)
		}
	}
	addTerms(topic, 2)
	addTerms(message, 3)
	for _, alias := range aliases {
		addTerms(alias, 1)
	}
	courseID = strings.TrimSpace(courseID)
	tx, err := c.store.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := checkMemoryCourse(ctx, tx, courseID); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT id, course_id, category, content, evidence_count, confidence, last_seen_at, created_at
		FROM user_memory_items
		WHERE course_id = ? OR course_id = ''
		ORDER BY confidence DESC, evidence_count DESC, last_seen_at DESC, id ASC`, courseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type match struct {
		MemoryItem
		score int
	}
	var relevant []match
	var courseStyle, globalStyle MemoryItem
	for rows.Next() {
		var item MemoryItem
		if err := rows.Scan(&item.ID, &item.CourseID, &item.Category, &item.Content, &item.EvidenceCount, &item.Confidence, &item.LastSeenAt, &item.CreatedAt); err != nil {
			return nil, err
		}
		score := 0
		for term := range recallTerms(item.Content) {
			score += weights[term]
		}
		if score > 0 {
			relevant = append(relevant, match{item, score})
		} else if item.Category == "preference" && isBroadTeachingPreference(item.Content) {
			if item.CourseID != "" && courseStyle.ID == "" {
				courseStyle = item
			} else if item.CourseID == "" && globalStyle.ID == "" {
				globalStyle = item
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(relevant, func(a, b match) int {
		if a.score == b.score && (a.CourseID == "") != (b.CourseID == "") {
			if a.CourseID != "" {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.score, a.score)
	})

	items := make([]MemoryItem, 0, limit)
	styles := make([]MemoryItem, 0, 2)
	seen := make(map[string]bool)
	maxGlobal := max(1, limit/2)
	globalCount := 0
	appendUnique := func(to *[]MemoryItem, item MemoryItem) {
		key := strings.ToLower(strings.Join(strings.Fields(item.Content), " "))
		if item.ID == "" || seen[key] || item.CourseID == "" && globalCount >= maxGlobal {
			return
		}
		*to = append(*to, item)
		seen[key] = true
		if item.CourseID == "" {
			globalCount++
		}
	}
	if len(relevant) > 0 {
		// The best match takes precedence over optional presentation preferences.
		appendUnique(&items, relevant[0].MemoryItem)
		relevant = relevant[1:]
	}
	for _, item := range []MemoryItem{courseStyle, globalStyle} {
		if len(items)+len(styles) < limit {
			appendUnique(&styles, item)
		}
	}
	for _, item := range relevant {
		if len(items)+len(styles) >= limit {
			break
		}
		appendUnique(&items, item.MemoryItem)
	}
	return append(items, styles...), nil
}

var recallFiller = strings.NewReplacer(
	"请解释", " ", "想了解", " ", "有什么区别", " ", "是什么意思", " ", "是什么", " ",
	"从哪里开始", " ", "你能不能", " ", "我想知道", " ", "我不太理解", " ", "我不明白", " ",
	"我应该", " ", "我该", " ", "关于", " ", "可以", " ", "请问", " ", "怎么", " ",
	"如何", " ", "什么", " ", "为什么", " ", "一下", " ", "还是", " ", "但是", " ",
)

var recallStopWords = map[string]bool{
	"about": true, "again": true, "also": true, "and": true, "another": true, "are": true,
	"can": true, "could": true, "does": true, "example": true, "explain": true, "first": true, "from": true,
	"have": true, "help": true, "here": true, "how": true, "into": true, "its": true, "problem": true, "problems": true,
	"just": true, "let": true, "mean": true, "method": true, "more": true, "much": true, "need": true,
	"one": true, "only": true, "our": true, "please": true, "rule": true, "rules": true, "show": true, "should": true,
	"some": true, "step": true, "take": true, "than": true, "that": true, "the": true,
	"their": true, "them": true, "then": true, "there": true, "these": true, "this": true,
	"through": true, "use": true, "using": true, "want": true, "was": true, "way": true, "why": true,
	"were": true, "what": true, "when": true, "where": true, "which": true, "will": true,
	"with": true, "would": true, "you": true, "your": true,
	"公式": true, "定理": true, "法则": true, "算法": true, "方法": true, "问题": true, "例子": true,
	"这个": true, "那个": true, "步骤": true, "考点": true, "练习": true, "解释": true, "理解": true,
}

func recallTerms(text string) map[string]bool {
	terms := make(map[string]bool)
	var run []rune
	han := false
	flush := func() {
		if han {
			// Two or three Han characters preserve topic overlap even when one
			// side has particles or uses a longer compound.
			for start := range run {
				for size := 2; size <= 3 && start+size <= len(run); size++ {
					if term := string(run[start : start+size]); !recallStopWords[term] {
						terms[term] = true
					}
				}
			}
		} else if len(run) > 1 {
			word := string(run)
			if !recallStopWords[word] && strings.ContainsFunc(word, unicode.IsLetter) {
				terms[word] = true
			}
		}
		run = run[:0]
	}
	for _, ch := range recallFiller.Replace(strings.ToLower(text)) {
		isHan := unicode.Is(unicode.Han, ch)
		if !unicode.IsLetter(ch) && !unicode.IsDigit(ch) {
			flush()
			continue
		}
		if isHan != han {
			flush()
			han = isHan
		}
		run = append(run, ch)
	}
	flush()
	return terms
}

var teachingStyle = regexp.MustCompile(`(?i)^(?:请|我喜欢|我偏好|优先|我想|希望|默认|先|用|以|讲|给|please\s+|i prefer\s+|prefer\s+|use\s+|give\s+)*(?:中英双语|双语|中文讲解|英文讲解|图解|画图|几何直觉|直觉|逐步|一步步|分步骤|简洁|示例|slow(?:ly)?\b|concise\b|brief\b|step[- ]by[- ]step\b|diagrams?\b|visual(?:ly)?\b|bilingual\b|in english\b|in chinese\b)`)
var preferenceScope = regexp.MustCompile(`(?i)\[|【|仅在|仅限|遇到|针对|用于|如果|在.{1,16}(?:中|时)|(?:讲解?|图解|解释|说明)\s+[a-z0-9]|\b(?:for|when|only if)\s+`)

func isBroadTeachingPreference(text string) bool {
	text = strings.TrimSpace(text)
	return teachingStyle.MatchString(text) && !preferenceScope.MatchString(text)
}
