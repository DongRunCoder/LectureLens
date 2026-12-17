package rsi

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// CollectSignals harvests real failure & preference signals from Eval runs, Agent traces,
// user-verified transcript edits, and FSRS error patterns.
func (e *Engine) CollectSignals(ctx context.Context, limit int) ([]Signal, error) {
	if limit <= 0 || limit > 30 {
		limit = 15
	}
	signals := make([]Signal, 0, limit)

	// 1. Failing or sub-optimal cases from recent eval_runs.
	evalRows, err := e.store.DB().QueryContext(ctx, `
		SELECT label, skill_id, overall_score, cases_json
		FROM eval_runs ORDER BY created_at DESC LIMIT 5`)
	if err == nil {
		defer evalRows.Close()
		for evalRows.Next() {
			var label, skID, casesJSON string
			var score float64
			if evalRows.Scan(&label, &skID, &score, &casesJSON) != nil {
				continue
			}
			var cases []struct {
				Name   string  `json:"name"`
				Passed bool    `json:"passed"`
				Score  float64 `json:"score"`
				Detail string  `json:"detail"`
			}
			if json.Unmarshal([]byte(casesJSON), &cases) == nil {
				for _, c := range cases {
					if !c.Passed || c.Score < 0.9 {
						signals = append(signals, Signal{
							Kind:      "eval_gap",
							Scope:     skID,
							SummaryZh: fmt.Sprintf("评测项「%s」得分 %.0f%%（%s）", c.Name, c.Score*100, label),
							Detail:    c.Detail,
							Severity:  0.9,
						})
					}
				}
			}
		}
	}

	// 2. Failed or high-retry agent_runs from Trace Inspector.
	traceRows, err := e.store.DB().QueryContext(ctx, `
		SELECT agent_type, skill_id, input_summary, status, total_steps
		FROM agent_runs
		WHERE status != 'ok' OR total_steps >= 5
		ORDER BY created_at DESC LIMIT 6`)
	if err == nil {
		defer traceRows.Close()
		for traceRows.Next() {
			var aType, skID, inSum, st string
			var steps int
			if traceRows.Scan(&aType, &skID, &inSum, &st, &steps) == nil {
				signals = append(signals, Signal{
					Kind:      "trace_retry",
					Scope:     skID,
					SummaryZh: fmt.Sprintf("Agent [%s] 出现状态 %s（%d 步）", aType, st, steps),
					Detail:    inSum,
					Severity:  0.8,
				})
			}
		}
	}

	// 3. Human preference feedback: user-verified transcript edits (ASR phonetic gaps!).
	segRows, err := e.store.DB().QueryContext(ctx, `
		SELECT raw_text, repaired_text
		FROM transcript_segments
		WHERE is_user_verified = 1 AND repaired_text != '' AND lower(raw_text) != lower(repaired_text)
		ORDER BY created_at DESC LIMIT 5`)
	if err == nil {
		defer segRows.Close()
		for segRows.Next() {
			var rawTxt, repTxt string
			if segRows.Scan(&rawTxt, &repTxt) == nil {
				signals = append(signals, Signal{
					Kind:      "diff_revert",
					Scope:     "bilingual_rule",
					SummaryZh: "用户人工核验了课堂转写术语修正，可蒸馏为永久检索/热词规则",
					Detail:    fmt.Sprintf("%s => %s", clipStr(rawTxt, 60), clipStr(repTxt, 60)),
					Severity:  0.75,
				})
			}
		}
	}

	// 4. Recurring FSRS mastery error patterns.
	mRows, err := e.store.DB().QueryContext(ctx, `
		SELECT topic, error_patterns_json, fsrs_lapses
		FROM topic_mastery
		WHERE wrong_count > 0 OR fsrs_lapses > 0 OR error_patterns_json != '[]'
		ORDER BY fsrs_lapses DESC, wrong_count DESC LIMIT 6`)
	if err == nil {
		defer mRows.Close()
		for mRows.Next() {
			var topic, epJSON string
			var lapses int
			if mRows.Scan(&topic, &epJSON, &lapses) == nil {
				var eps []string
				_ = json.Unmarshal([]byte(epJSON), &eps)
				if len(eps) > 0 || lapses > 0 {
					signals = append(signals, Signal{
						Kind:      "mastery_error",
						Scope:     topic,
						SummaryZh: fmt.Sprintf("考点「%s」出现高频易错（Lapses=%d）", topic, lapses),
						Detail:    strings.Join(eps, "；"),
						Severity:  0.85,
					})
				}
			}
		}
	}

	if len(signals) > limit {
		signals = signals[:limit]
	}
	return signals, nil
}

func clipStr(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	return string(r[:maxRunes]) + "…"
}
