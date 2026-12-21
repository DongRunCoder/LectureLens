package eval

import (
	"context"
	"database/sql"
	"sort"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
)

func (h *Harness) RunGolden(ctx context.Context, id, label string, v *secrets.Vault) (EvalRun, error) {
	sk, ok := h.skills.Get(id)
	if !ok {
		return EvalRun{}, ErrEvalSkillNotFound
	}
	cases, err := h.ListGolden(ctx, "", sk.ID)
	if err != nil {
		return EvalRun{}, err
	}
	return h.runGolden(ctx, cases, sk, label, v, v.ChatRevision())
}

func (h *Harness) CompareGolden(ctx context.Context, a, b skills.Skill, v *secrets.Vault) (EvalComparison, error) {
	if a.ID == "" || b.ID != a.ID {
		return EvalComparison{}, ErrIncompatibleRuns
	}
	cases, err := h.ListGolden(ctx, "", a.ID)
	if err != nil {
		return EvalComparison{}, err
	}
	rev := v.ChatRevision()
	before, err := h.runGolden(ctx, cases, a, "A · current", v, rev)
	if err != nil {
		return EvalComparison{}, err
	}
	after, err := h.runGolden(ctx, cases, b, "B · candidate", v, rev)
	if err != nil {
		return EvalComparison{}, err
	}
	return h.CompareRuns(ctx, before.ID, after.ID)
}

func (h *Harness) runGolden(ctx context.Context, cases []GoldenCase, sk skills.Skill, label string, v *secrets.Vault, rev uint64) (EvalRun, error) {
	if len(cases) == 0 {
		return EvalRun{}, ErrGoldenEmpty
	}
	key, ok := v.ResolveChatKey()
	if !ok || h.deepseek == nil {
		return EvalRun{}, ErrJudgeUnconfigured
	}
	check := func() error {
		if rev != v.ChatRevision() {
			return ErrIncomplete
		}
		return ctx.Err()
	}
	run := EvalRun{ID: genEvalID(), SuiteName: "Golden trajectory v1", Mode: "golden", Label: llm.ScrubSecrets(v.Redact(label)), SkillID: sk.ID, Model: "deepseek-chat", Metrics: map[string]float64{}, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano), Provenance: EvalProvenance{SkillRevision: sk.Revision(), SkillVersion: sk.Version}}
	ar := h.tracer.StartRun(ctx, "golden_eval", "", sk.ID, run.ID)
	run.Provenance.TraceRunID = ar.ID()
	status := "error"
	defer func() { ar.Finish(context.WithoutCancel(ctx), status, run.ID) }()
	ctx = ar.Context(ctx)
	var totals Trajectory
	var durations []int64
	var passed float64
	for _, g := range cases {
		if err := check(); err != nil {
			return EvalRun{}, err
		}
		span := ar.StartSpan("case", g.Source, "", map[string]string{"case_id": g.ID})
		replay := replay{Harness: h, ctx: ctx, g: g, key: key, sk: sk, check: check, run: ar}
		result, err := replay.score()
		if err != nil {
			span.End(ctx, "error", nil, 0)
			return EvalRun{}, err
		}
		s := result.Trajectory
		span.End(ctx, "ok", map[string]bool{"passed": result.Passed}, s.Tokens)
		run.Cases = append(run.Cases, result)
		if result.Passed {
			passed++
		}
		for name, ok := range map[string]bool{"tool_trajectory_accuracy": s.Tools, "citation_faithfulness": s.Citations, "answer_correctness": s.Correct} {
			if _, exists := run.Metrics[name]; !exists {
				run.Metrics[name] = 0
			}
			if ok {
				run.Metrics[name] += 100 / float64(len(cases))
			}
		}
		durations = append(durations, result.Duration)
		totals.Prompt += s.Prompt
		totals.Cached += s.Cached
		totals.Tokens += s.Tokens
		run.TotalCost += s.Cost
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	n := float64(len(cases))
	overall := passed * 100 / n
	run.OverallScore = &overall
	run.ScoredCases = len(cases)
	run.Trajectory = &Efficiency{AverageTokens: float64(totals.Tokens) / n, CacheHitRatio: float64(totals.Cached) / float64(max(1, totals.Prompt)), AverageCost: run.TotalCost / n, P95: durations[(95*len(durations)-1)/100]}
	if d, err := h.tracer.GetRunDetail(ctx, ar.ID()); err == nil {
		for _, c := range d.Calls {
			model := c.ProviderRoute
			if !model.Success {
				continue
			}
			index := -1
			for i, item := range run.Provenance.Models {
				if item.Feature == c.Feature && item.Provider == model.Provider && item.Model == model.Model {
					index = i
					break
				}
			}
			if index < 0 {
				run.Provenance.Models = append(run.Provenance.Models, EvalModelUsage{Feature: c.Feature, Provider: model.Provider, Model: model.Model, Requests: 1})
			} else {
				run.Provenance.Models[index].Requests++
			}
		}
	}
	err := h.store.WriteTxGuarded(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO eval_runs(id,suite_name,mode,label,skill_id,model,overall_score,metrics_json,cases_json,total_cost,created_at,provenance_json,trajectory_scores_json)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, run.ID, run.SuiteName, run.Mode, strings.TrimSpace(run.Label), sk.ID, run.Model, overall, encode(run.Metrics), encode(run.Cases), run.TotalCost, run.CreatedAt, encode(run.Provenance), encode(run.Trajectory))
		return err
	}, func(commit func() error) error { return v.GuardChat(rev, commit) })
	if err != nil {
		return EvalRun{}, err
	}
	status = "ok"
	return run, nil
}

func changes(a, b []EvalCaseResult) []Change {
	prior := map[string]EvalCaseResult{}
	for _, c := range a {
		prior[c.ID] = c
	}
	items := []Change{}
	state := func(c EvalCaseResult) string {
		if c.Skipped {
			return "skipped"
		}
		if c.Passed {
			return "pass"
		}
		return "fail"
	}
	for _, c := range b {
		old := prior[c.ID]
		regression := old.Passed && !c.Passed || old.Score > c.Score
		if x, y := old.Trajectory, c.Trajectory; x != nil && y != nil {
			regression = regression || x.Tools && !y.Tools || x.Correct && !y.Correct || x.Citations && !y.Citations
		}
		items = append(items, Change{c.ID, state(old) + " -> " + state(c), regression})
	}
	return items
}
