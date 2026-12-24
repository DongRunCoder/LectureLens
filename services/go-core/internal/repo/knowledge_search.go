package repo

import (
	"context"
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

type knowledgeSource struct {
	statement string
	scope     string
	fts       string
	join      string
}

var knowledgeSources = []knowledgeSource{
	{
		"SELECT 'slide', p.id AS source_id, d.id, '', d.title, p.page_no, 0, p.study_text AS body, d.doc_type FROM documents d JOIN searchable_pages p ON d.is_active=1 AND p.document_id = d.id",
		"d.course_id", "document_pages_fts", "p.id = f.page_id",
	},
	{
		"SELECT 'transcript', s.id AS source_id, '', l.id, l.title, 0, s.start_ms, trim(COALESCE(NULLIF(s.repaired_text, ''), s.raw_text) || CASE WHEN s.zh_translation != '' THEN char(10) || s.zh_translation ELSE '' END) AS body, '' FROM lectures l JOIN transcript_knowledge s ON s.lecture_id = l.id",
		"l.course_id", "transcript_fts", "s.id = f.segment_id",
	},
	{
		"SELECT 'snapshot', b.id AS source_id, '', l.id, l.title, 0, b.timestamp_ms, trim(b.ocr_markdown) AS body, '' FROM lectures l JOIN snapshots b ON b.lecture_id = l.id",
		"l.course_id", "snapshot_fts", "b.id = f.snapshot_id",
	},
}

var (
	knowledgeTokens = regexp.MustCompile(`\p{Han}+|[\p{Latin}\p{Greek}0-9_]+|[⁰¹²³⁴⁵⁶⁷⁸⁹₀₁₂₃₄₅₆₇₈₉∇∂∑∏∫√∞≠≤≥≈±×÷·⋅−+\-*=^|%<>]`)
	hanFiller       = regexp.MustCompile(`请解释(?:一下)?|请介绍(?:一下)?|请问|是什么意思|是什么|什么是|课程里的?|有什么区别|怎么理解|为什么|怎么|如何`)
	asciiWord       = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	formulaContext  = regexp.MustCompile(`[(){}\[\]⁰¹²³⁴⁵⁶⁷⁸⁹₀₁₂₃₄₅₆₇₈₉∇∂∑∏∫√∞≠≤≥≈±×÷·⋅−+*=^|%<>]`)
	englishFillers  = strings.Fields("what which how why where explain describe does do did is are was were of in for to my me a an the and or its it be with on about please can could would")
)

var latexSymbols = map[string]string{
	"alpha": "α", "beta": "β", "gamma": "γ", "Gamma": "Γ", "delta": "δ", "Delta": "Δ", "epsilon": "ε",
	"theta": "θ", "lambda": "λ", "Lambda": "Λ", "mu": "μ", "pi": "π", "sigma": "σ", "Sigma": "Σ",
	"phi": "φ", "omega": "ω", "nabla": "∇", "partial": "∂", "sum": "∑", "prod": "∏", "int": "∫",
	"infty": "∞", "sqrt": "√", "cdot": "·", "times": "×", "pm": "±", "approx": "≈", "neq": "≠",
	"leq": "≤", "geq": "≥",
}

type lexicalToken struct {
	Text   string  `json:"text"`
	Weight float64 `json:"weight"`
	match  *regexp.Regexp
}

type lexicalQuery struct {
	groups  [][]lexicalToken
	literal []lexicalToken
	fts     string
}

const maxLexicalGroups = 16

func parseLexicalQuery(query string) lexicalQuery {
	if letters := []rune(query); len(letters) > 512 {
		query = string(letters[:512])
	}
	query = strings.TrimSpace(hanFiller.ReplaceAllString(query, " "))
	formula := formulaContext.MatchString(query) || len([]rune(query)) == 1
	var out lexicalQuery
	var fts []string
	var primaryLiterals, alternateLiterals []lexicalToken
	seen := make(map[string]bool)
	for _, span := range knowledgeTokens.FindAllStringIndex(query, 40) {
		term := query[span[0]:span[1]]
		if span[0] > 0 && query[span[0]-1] == '\\' && latexSymbols[term] != "" {
			term = latexSymbols[term]
		}
		first, _ := utf8.DecodeRuneInString(term)
		han := unicode.Is(unicode.Han, first)
		if han && utf8.RuneCountInString(term) == 1 && strings.ContainsRune("的了呢吗么与和在是对", first) {
			continue
		}
		word := !han && (unicode.IsLetter(first) || (first >= '0' && first <= '9') || first == '_')
		symbol := word && utf8.RuneCountInString(term) == 1 && unicode.IsLetter(first)
		key := strings.ToLower(term)
		isVariable := symbol && (formula || unicode.IsUpper(first))
		if symbol {
			key = term
		}
		if seen[key] || (word && !isVariable && slices.Contains(englishFillers, key)) {
			continue
		}
		seen[key] = true
		weight := 1.0
		if !word && !han && !strings.ContainsRune("∇∂∑∏∫√∞≠≤≥≈±", first) {
			// Common operators contribute context without outweighing named concepts.
			weight = 0.45
		}
		group := []lexicalToken{newLexicalToken(term, weight, word, symbol)}
		if word || han {
			fts = append(fts, "\""+term+"\"")
		}
		if han {
			letters := []rune(term)
			for size := 3; size >= 2; size-- {
				for i := 0; len(letters) > size && i+size <= len(letters) && i < 12; i++ {
					group = append(group, newLexicalToken(string(letters[i:i+size]), 0.12*float64(size), false, false))
				}
			}
		}
		var variants []string
		for name, glyph := range latexSymbols {
			if glyph == term {
				variants = append(variants, "\\"+name)
				fts = append(fts, "\""+name+"\"")
			}
		}
		switch term {
		case "-":
			variants = append(variants, "−")
		case "−":
			variants = append(variants, "-")
		case "·":
			variants = append(variants, "⋅")
		case "⋅":
			variants = append(variants, "·", "\\cdot")
		}
		for _, variant := range variants {
			token := newLexicalToken(variant, weight, false, true)
			if strings.HasPrefix(variant, "\\") {
				token.match = regexp.MustCompile(regexp.QuoteMeta(variant) + `\b`)
			}
			group = append(group, token)
		}
		if len(variants) > 0 || han || !word || (symbol && unicode.Is(unicode.Greek, first)) {
			primaryLiterals = append(primaryLiterals, group[0])
			alternateLiterals = append(alternateLiterals, group[1:]...)
		}
		out.groups = append(out.groups, group)
		if len(out.groups) == maxLexicalGroups {
			break
		}
	}
	out.literal = append(primaryLiterals, alternateLiterals[:min(len(alternateLiterals), 32-len(primaryLiterals))]...)
	out.fts = strings.Join(fts, " OR ")
	return out
}

func newLexicalToken(text string, weight float64, word, caseSensitive bool) lexicalToken {
	pattern := regexp.QuoteMeta(text)
	if word && asciiWord.MatchString(text) {
		pattern = `\b` + pattern + `\b`
	}
	if !caseSensitive {
		pattern = "(?i)" + pattern
	}
	return lexicalToken{Text: text, Weight: weight, match: regexp.MustCompile(pattern)}
}

type lexicalCandidate struct {
	hit      KnowledgeHit
	strength []float64
	ftsRank  int
	score    float64
}

func (r *Repository) HasCourseSearchMaterial(ctx context.Context, courseID string, teachingOnly bool) (bool, error) {
	var exists bool
	err := r.store.DB().QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM documents d JOIN searchable_pages p ON d.is_active=1 AND d.id = p.document_id
		WHERE d.course_id = ? AND (NOT ? OR d.doc_type NOT IN ('past_exam', 'homework'))
		  AND p.study_text <> ''
 UNION ALL SELECT 1 FROM lectures l JOIN snapshots b ON b.lecture_id=l.id WHERE l.course_id=? AND trim(b.ocr_markdown)<>''
		UNION ALL
		SELECT 1 FROM lectures l JOIN transcript_knowledge s ON s.lecture_id = l.id
		WHERE l.course_id = ? AND (trim(s.raw_text) <> '' OR trim(s.repaired_text) <> '' OR trim(s.zh_translation) <> '')
	)`, courseID, teachingOnly, courseID, courseID).Scan(&exists)
	return exists, err
}

func (r *Repository) SearchCourseKnowledge(ctx context.Context, courseID, query string, limit int) ([]KnowledgeHit, error) {
	return r.searchCourseKnowledge(ctx, courseID, query, limit, false)
}

func (r *Repository) SearchCourseTeachingKnowledge(ctx context.Context, courseID, query string, limit int) ([]KnowledgeHit, error) {
	return r.searchCourseKnowledge(ctx, courseID, query, limit, true)
}

func (r *Repository) searchCourseKnowledge(ctx context.Context, courseID, query string, limit int, teachingOnly bool) ([]KnowledgeHit, error) {
	if limit <= 0 {
		limit = 8
	}
	if _, err := r.GetCourse(ctx, courseID); err != nil {
		return nil, err
	}
	lex := parseLexicalQuery(query)
	if len(lex.groups) == 0 {
		return []KnowledgeHit{}, nil
	}

	// Pull bounded candidates from both retrieval methods and all source types.
	// A common literal can use its whole lane without excluding a rare FTS hit.
	pool := make(map[string]*lexicalCandidate)
	budget := max(48, limit*2)
	literals, _ := json.Marshal(lex.literal)
	for _, source := range knowledgeSources {
		scoped := " WHERE " + source.scope + " = ?"
		if teachingOnly && source.fts == "document_pages_fts" {
			scoped += " AND d.doc_type NOT IN ('past_exam', 'homework')"
		}
		if lex.fts != "" {
			statement := source.statement + " JOIN " + source.fts + " f ON " + source.join + scoped +
				" AND " + source.fts + " MATCH ? ORDER BY bm25(" + source.fts + "), source_id LIMIT ?"
			if err := r.loadLexicalCandidates(ctx, pool, true, statement, courseID, lex.fts, budget); err != nil {
				return nil, err
			}
		}
		if len(lex.literal) > 0 {
			statement := "WITH scoped AS (" + source.statement + scoped + `)
				SELECT scoped.* FROM scoped, (SELECT ? AS terms)
				WHERE EXISTS (SELECT 1 FROM json_each(terms) WHERE instr(body, json_extract(value, '$.text')) > 0)
				ORDER BY (SELECT sum(CASE WHEN instr(body, json_extract(value, '$.text')) > 0 THEN json_extract(value, '$.weight') ELSE 0 END) FROM json_each(terms)) DESC, source_id LIMIT ?`
			if err := r.loadLexicalCandidates(ctx, pool, false, statement, courseID, string(literals), budget); err != nil {
				return nil, err
			}
		}
	}
	candidates := make([]*lexicalCandidate, 0, len(pool))
	frequencies := make([]int, len(lex.groups))
	for _, candidate := range pool {
		candidate.strength = make([]float64, len(lex.groups))
		for i, group := range lex.groups {
			for _, term := range group {
				if term.match.MatchString(candidate.hit.Snippet) {
					candidate.strength[i] = max(candidate.strength[i], term.Weight)
				}
			}
			if candidate.strength[i] > 0 {
				frequencies[i]++
			}
		}
		candidates = append(candidates, candidate)
	}
	weights := make([]float64, len(frequencies))
	for i, count := range frequencies {
		weights[i] = 1 + math.Log(float64(len(candidates)+1)/float64(count+1))
	}
	for _, candidate := range candidates {
		for i, strength := range candidate.strength {
			candidate.score += weights[i] * strength
		}
		if candidate.score > 0 && candidate.ftsRank > 0 {
			// FTS table corpus sizes differ. Use rank only as a small tie-breaker.
			candidate.score += 1.0 / float64(30+candidate.ftsRank)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		return candidates[i].hit.SourceID < candidates[j].hit.SourceID
	})

	hits := make([]KnowledgeHit, 0, min(len(candidates), limit))
	for _, candidate := range candidates {
		if candidate.score == 0 || len(hits) == limit {
			break
		}
		hit := candidate.hit
		label, err := r.KnowledgeCitation(ctx, courseID, hit)
		if err != nil {
			return nil, err
		}
		hit.Citation = label
		if hit.Kind == "transcript" {
			hit.StartMS = hit.TimestampMS
			if err := r.store.DB().QueryRowContext(ctx, "SELECT COALESCE(chunk_id,''),end_ms FROM transcript_segments WHERE id=?", hit.SourceID).Scan(&hit.ChunkID, &hit.EndMS); err != nil {
				return nil, err
			}
		}
		heading, _, _ := strings.Cut(hit.Snippet, "\n")
		if letters := []rune(heading); len(letters) > 120 {
			heading = string(letters[:120])
		}
		hit.SourceHeading = heading
		hit.sourceRevision = knowledgeRevision(hit.Snippet)
		hit.Snippet = excerptForLexicalQuery(hit.Snippet, lex, weights)
		hits = append(hits, hit)
	}
	return hits, nil
}

func (r *Repository) loadLexicalCandidates(ctx context.Context, pool map[string]*lexicalCandidate, fts bool, statement string, args ...any) error {
	rows, err := r.store.DB().QueryContext(ctx, statement, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rank := 1; rows.Next(); rank++ {
		var hit KnowledgeHit
		if err := rows.Scan(&hit.Kind, &hit.SourceID, &hit.DocumentID, &hit.LectureID,
			&hit.Title, &hit.PageNo, &hit.TimestampMS, &hit.Snippet, &hit.DocType); err != nil {
			return err
		}
		key := hit.Kind + ":" + hit.SourceID
		if _, exists := pool[key]; !exists {
			pool[key] = &lexicalCandidate{hit: hit}
		}
		if fts {
			pool[key].ftsRank = rank
		}
	}
	return rows.Err()
}

// KnowledgeExcerpt returns an unmodified window of source text near the most
// relevant matches. Both lexical and vector hits use this same evidence format.
func KnowledgeExcerpt(text, query string) string {
	return excerptForLexicalQuery(text, parseLexicalQuery(query), nil)
}

func excerptForLexicalQuery(text string, query lexicalQuery, weights []float64) string {
	const width = 360
	const contextBefore = 52
	letters := []rune(text)
	if len(letters) <= width {
		return text
	}
	type match struct {
		byteStart, runeWidth, position, group int
		weight                                float64
	}
	var matches []match
	for i, group := range query.groups {
		const matchesPerGroup = 24
		count := 0
		for _, term := range group {
			weight := term.Weight
			if weights != nil {
				weight *= weights[i]
			}
			for _, span := range term.match.FindAllStringIndex(text, matchesPerGroup-count) {
				matches = append(matches, match{byteStart: span[0], runeWidth: utf8.RuneCountInString(text[span[0]:span[1]]), group: i, weight: weight})
				count++
			}
			if count == matchesPerGroup {
				break
			}
		}
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].byteStart < matches[j].byteStart })
	lastByte, position := 0, 0
	for i := range matches {
		position += utf8.RuneCountInString(text[lastByte:matches[i].byteStart])
		lastByte = matches[i].byteStart
		matches[i].position = position
	}

	bestScore, start, first := 0.0, 0, 0
	for _, item := range matches {
		windowStart := min(max(0, item.position-contextBefore), len(letters)-width)
		for first < len(matches) && matches[first].position < windowStart {
			first++
		}
		var maxGroup [maxLexicalGroups]float64
		score := 0.0
		// A term near another equally useful term is worth keeping in the same window.
		for j := first; j < len(matches) && matches[j].position < windowStart+width; j++ {
			next := matches[j]
			if next.position+next.runeWidth <= windowStart+width && next.weight > maxGroup[next.group] {
				score += next.weight - maxGroup[next.group]
				maxGroup[next.group] = next.weight
			}
		}
		if score > bestScore {
			bestScore = score
			start = windowStart
		}
	}
	excerpt := strings.TrimSpace(string(letters[start : start+width]))
	if start > 0 {
		excerpt = "…" + excerpt
	}
	if start+width < len(letters) {
		excerpt += "…"
	}
	return excerpt
}
