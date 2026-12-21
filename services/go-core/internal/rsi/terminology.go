package rsi

import (
	"context"
	_ "embed"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"regexp"
	"strings"
)

//go:embed terminology.tsv
var terminology string
var pairedTerm = regexp.MustCompile(`([A-Za-z][A-Za-z-]*(?: [A-Za-z][A-Za-z-]*){0,3})\s*[(（]([\p{Han}]{2,14})[)）]`)

func (e *Engine) courseAliases(ctx context.Context, id string) ([]bilingualAlias, error) {
	rows, err := e.store.DB().QueryContext(ctx, `SELECT p.raw_text||char(10)||p.enhanced_markdown FROM document_pages p JOIN documents d ON p.document_id=d.id
 WHERE d.course_id=? AND d.doc_type IN ('slides','study_guide')
 UNION ALL SELECT s.repaired_text||char(10)||s.zh_translation FROM transcript_segments s JOIN lectures l ON s.lecture_id=l.id WHERE l.course_id=? AND s.is_user_verified=1`, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var candidates []bilingualAlias
	seen := map[string]bool{}
	add := func(zh, en string) {
		if !seen[zh] {
			candidates = append(candidates, bilingualAlias{zh, en})
			seen[zh] = true
		}
	}
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		for _, m := range pairedTerm.FindAllStringSubmatch(body, 24) {
			add(m[2], m[1])
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// The offline lexicon only supplies translations. Each entry still requires
	// evidence and a measured recall gap in the user's own course.
	for _, line := range strings.Split(strings.TrimSpace(terminology), "\n") {
		en, zh, ok := strings.Cut(line, "\t")
		if ok {
			add(strings.TrimSpace(zh), en)
		}
	}
	return candidates, nil
}

func (e *Engine) evaluateAlias(ctx context.Context, id string, alias bilingualAlias) ([]evalCase, error) {
	search := rag.NewEngine(e.store, repo.New(e.store), nil)
	opts := rag.SearchOptions{LocalOnly: true, TeachingOnly: true}
	control, err := search.HybridSearch(ctx, id, alias.TermEn, 3, opts)
	if err != nil || len(control.Hits) == 0 {
		return nil, err
	}
	ref := control.Hits[0].SourceID
	matches := func(query string) bool {
		result, err := search.HybridSearch(ctx, id, query, 3, opts)
		return err == nil && len(result.Hits) > 0 && result.Hits[0].SourceID == ref
	}
	baseline := matches(alias.TermZh)
	opts.TrialAlias = func(q string) string {
		if strings.Contains(q, alias.TermZh) {
			return alias.TermEn
		}
		return ""
	}
	cases := []evalCase{{ID: "recall", Metric: "cross_lingual_recall", Name: "课程原文召回", Passed: !baseline && matches(alias.TermZh), Detail: ref},
		{ID: "control", Metric: "control_query", Name: "英文检索结果保持稳定", Passed: matches(alias.TermEn), Detail: ref}}
	for i := range cases {
		if cases[i].Passed {
			cases[i].Score = 1
		}
	}
	return cases, nil
}
