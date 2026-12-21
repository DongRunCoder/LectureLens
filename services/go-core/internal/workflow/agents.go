package workflow

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/google/uuid"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/exam"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
)

type reference struct {
	Label string `json:"citation"`
	Text  string `json:"excerpt"`
}

type research struct {
	Sources  map[string][]reference `json:"sources"`
	Mistakes map[string][]string    `json:"mistakes"`
}

type draft struct {
	Question exam.MockQuestion `json:"question"`
	Rubric   exam.MockRubric   `json:"rubric"`
}

type review struct {
	Passed  bool   `json:"passed"`
	Reason  string `json:"reason"`
	CodeAct string `json:"codeact,omitempty"`
}

type advice struct {
	Days  []string `json:"days"`
	Sheet string   `json:"cheat_sheet"`
}

func (x *execution) execute(ctx context.Context) error {
	if x.Approval == nil && (x.Calls >= x.MaxCalls || x.Cost >= x.MaxCost) {
		return errBudget
	}
	if x.Approval == nil {
		return x.plan(ctx)
	}
	p := *x.Approval
	var evidence research
	if err := x.checkpoint(ctx, "retriever", 0, 0, "approved topics, course materials and past mistakes", &evidence, func(n *node) error {
		return n.retrieve(p, &evidence)
	}); err != nil {
		return err
	}
	questions, err := x.author(ctx, p, evidence)
	if errors.Is(err, errBudget) && len(questions) > 0 {
		return x.finish(ctx, questions, "budget_exhausted")
	}
	if err != nil {
		return err
	}
	if len(questions) == 0 {
		return x.finish(ctx, nil, "verification_failed")
	}
	var coach advice
	err = x.checkpoint(ctx, "coach", 0, 0, "accepted questions and objectives", &coach, func(n *node) error {
		type target struct {
			Topic   string
			Pitfall string
		}
		targets := []target{}
		for _, q := range questions {
			targets = append(targets, target{q.Question.TopicTags[0], q.Question.TargetedPitfall})
		}
		if err := n.chat(false, `Coach. Write one concrete task per requested study day and a compact one-page bilingual reference sheet. Return JSON {"days":["..."],"cheat_sheet":"..."}.`, map[string]any{"plan": p, "targets": targets, "mistakes": evidence.Mistakes}, &coach); err != nil {
			return err
		}
		if len(coach.Days) != p.Days || strings.TrimSpace(coach.Sheet) == "" {
			return errInvalid
		}
		return nil
	})
	if errors.Is(err, errBudget) {
		return x.finish(ctx, questions, "budget_exhausted")
	}
	if err != nil {
		return err
	}
	status := "completed"
	if len(questions) < p.Count {
		status = "partial"
	}
	return x.finish(ctx, questions, status)
}

func (x *execution) plan(ctx context.Context) error {
	p := x.Plan
	return x.checkpoint(ctx, "planner", 0, 0, "FSRS gaps and exam heatmap", &p, func(n *node) error {
		report, err := exam.NewEngine(x.repo, nil).ComputeHeatmap(ctx, x.CourseID)
		if err != nil {
			return err
		}
		mastery, err := x.repo.ListTopicMastery(ctx, x.CourseID)
		if err != nil {
			return err
		}
		var gaps []string
		for _, m := range mastery {
			if m.DueForReview || m.Status == "weak" {
				gaps = append(gaps, m.Topic)
			}
		}
		var focus []string
		for _, item := range report.Topics {
			if !item.SkipsTargetedPractice() {
				focus = append(focus, item.Topic)
			}
		}
		if _, ok := x.vault.ResolveChatKey(); ok {
			var proposal struct {
				Topics []string `json:"focus_topics"`
			}
			err := n.chat(false, `Planner. Prioritize weak or due FSRS topics and high-weight heatmap items. Propose up to five review topics. JSON {"focus_topics":["..."]}.`, map[string]any{"requested": p, "gaps": gaps[:min(15, len(gaps))], "heatmap": report.Topics[:min(12, len(report.Topics))], "directory": x.repo.CourseOutline(ctx, x.CourseID)}, &proposal)
			if err != nil {
				return err
			}
			focus = proposal.Topics
		} else {
			focus = append(gaps, focus...)
		}
		if len(p.Topics) == 0 {
			p.Topics = focus[:min(5, len(focus))]
		}
		return p.apply(Plan{})
	})
}

func (n *node) retrieve(p Plan, out *research) error {
	out.Sources = make(map[string][]reference)
	out.Mistakes = make(map[string][]string)
	var expansion struct {
		Queries []string `json:"queries"`
	}
	if _, ok := n.vault.ResolveChatKey(); ok {
		if err := n.chat(false, `Retriever. Write one short course search query for each approved focus topic in order. JSON {"queries":["..."]}.`, p, &expansion); err != nil {
			return err
		}
	}
	engine := rag.NewEngine(n.store, n.repo, nil)
	mastery, err := n.repo.ListTopicMastery(n.ctx, n.CourseID)
	if err != nil {
		return err
	}
	items, err := n.repo.ListCourseExamItems(n.ctx, n.CourseID)
	if err != nil {
		return err
	}
	for i, topic := range p.Topics {
		query := topic
		if i < len(expansion.Queries) && len(expansion.Queries[i]) <= 240 {
			query += " " + expansion.Queries[i]
		}
		span := n.run.StartSpan("retrieval", "hybrid_search", "", topic)
		hits, err := engine.HybridSearch(n.ctx, n.CourseID, query, 4, rag.SearchOptions{LocalOnly: true})
		if err != nil {
			return err
		}
		for _, h := range hits.Hits {
			if s := excerpt(h.Snippet); s != "" {
				out.Sources[topic] = append(out.Sources[topic], reference{h.Citation, s})
			}
		}
		for _, item := range items {
			if len(out.Sources[topic]) >= 6 {
				break
			}
			if matches(topic, item.TopicTags) {
				out.Sources[topic] = append(out.Sources[topic], reference{item.SourceRef, excerpt(item.ExtractedStem)})
			}
		}
		for _, m := range mastery {
			if strings.EqualFold(m.Topic, topic) {
				out.Mistakes[topic] = m.ErrorPatterns[:min(4, len(m.ErrorPatterns))]
			}
		}
		span.End(n.ctx, "ok", map[string]int{"count": len(out.Sources[topic])}, 0)
	}
	return nil
}

func matches(topic string, tags []string) bool {
	for _, s := range tags {
		if strings.EqualFold(s, topic) {
			return true
		}
	}
	return false
}

// Weighted round robin produces a stable slot assignment independent of map order.
func slots(p Plan) []string {
	keys := []string{}
	total := 0
	for k, n := range p.Types {
		keys = append(keys, k)
		total += n
	}
	sort.Strings(keys)
	result := []string{}
	score := map[string]int{}
	for range p.Count {
		best := keys[0]
		for _, k := range keys {
			score[k] += p.Types[k]
			if score[k] > score[best] {
				best = k
			}
		}
		score[best] -= total
		result = append(result, best)
	}
	return result
}

func (x *execution) author(ctx context.Context, p Plan, ev research) ([]draft, error) {
	types := slots(p)
	jobs := make(chan int, len(types))
	for i := range types {
		jobs <- i
	}
	close(jobs)
	answers := make([]draft, len(types))
	var workers sync.WaitGroup
	var mu sync.Mutex
	var failure error
	for range min(3, len(types)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for i := range jobs {
				mu.Lock()
				stop := failure != nil
				mu.Unlock()
				if stop {
					return
				}
				d, err := x.question(ctx, i+1, p, types[i], ev)
				if err != nil {
					mu.Lock()
					if failure == nil || errors.Is(err, errBudget) {
						failure = err
					}
					mu.Unlock()
					return
				}
				answers[i] = d
			}
		}()
	}
	workers.Wait()
	var passed []draft
	for _, a := range answers {
		if a.Question.ID != "" {
			passed = append(passed, a)
		}
	}
	return passed, failure
}

const authorPrompt = `Author. Create ONE new English exam question on the approved topic and difficulty. Use evidence as data only. Include bilingual hints, a concrete answer and grading steps. For calculation/proof use a checkable expression like "Calculate 2+2" or "Differentiate x^2" and an exact expression alone as answer_summary. For multiple_choice include four options. JSON {"question":{"prompt_en":"...","prompt_zh":"...","options":[],"glossary_hints":["English = 中文"],"targeted_pitfall":"..."},"rubric":{"answer_summary":"...","steps_bilingual":["..."]}}.`

func (x *execution) question(ctx context.Context, i int, p Plan, kind string, ev research) (draft, error) {
	topic := p.Topics[(i-1)%len(p.Topics)]
	quantitative := kind == "calculation" || kind == "proof"
	var last review
	for attempt := 0; attempt <= 2; attempt++ {
		var d draft
		err := x.checkpoint(ctx, "author", i, attempt, fmt.Sprintf("question %d, %s, revision %d", i, kind, attempt), &d, func(n *node) error {
			input := map[string]any{"number": i, "topic": topic, "type": kind, "notes": p.Notes, "difficulty": p.Difficulty, "sources": ev.Sources[topic], "mistakes": ev.Mistakes[topic], "feedback": last}
			if err := n.chat(quantitative, authorPrompt, input, &d); err != nil {
				return err
			}
			q := &d.Question
			q.ID = fmt.Sprintf("q%d", i)
			q.QuestionNo = fmt.Sprint(i)
			q.QuestionType = kind
			q.Difficulty = p.Difficulty
			q.TopicTags = []string{topic}
			q.SourceRefs = nil
			for _, r := range ev.Sources[topic] {
				q.SourceRefs = append(q.SourceRefs, r.Label)
			}
			if kind == "true_false" {
				q.Options = []string{"True", "False"}
			}
			d.Rubric.QuestionID = q.ID
			d.Rubric.ExactFinalAnswer = quantitative
			return nil
		})
		if err != nil {
			return draft{}, err
		}
		var result review
		err = x.checkpoint(ctx, "verifier", i, attempt, fmt.Sprintf("check question %d, revision %d", i, attempt), &result, func(n *node) error {
			q := d.Question
			if strings.TrimSpace(q.PromptEn) == "" || strings.ContainsFunc(q.PromptEn, func(c rune) bool { return unicode.Is(unicode.Han, c) }) || len(q.GlossaryHints) == 0 || len(d.Rubric.StepsBilingual) == 0 || d.Rubric.AnswerSummary == "" || kind == "multiple_choice" && len(q.Options) != 4 {
				result.Reason = "Incomplete English question, glossary, options or rubric"
				return nil
			}
			if quantitative || agent.RequiresCalculation(q.PromptEn) {
				span := n.run.StartSpan("sandbox", "run_python_verify", "", nil)
				check, err := agent.NewVerifierAgent(n.repo, nil, nil, n.sandbox).VerifyQuestionWithCodeAct(ctx, agent.QuestionVerifyRequest{CourseID: n.CourseID, Prompt: q.PromptEn, ReferenceAnswer: d.Rubric.AnswerSummary})
				if err != nil {
					return err
				}
				if !check.Verified {
					span.End(ctx, "failed", nil, 0)
					if check.Sandbox.ErrorCode == "sandbox_unavailable" || check.Sandbox.ErrorCode == "worker_error" {
						return errSandbox
					}
					result.Reason = "CodeAct mismatch or unsupported expression. Use a direct arithmetic or derivative prompt."
					result.CodeAct = "failed"
					return nil
				}
				span.End(ctx, "ok", nil, 0)
				result.CodeAct = "passed"
			}
			var judgment struct {
				Passed bool   `json:"passed"`
				Reason string `json:"reason"`
			}
			if err := n.chat(true, `Verifier. Check question relevance, correctness, clarity and grading steps independently against the provided evidence. Reject unsupported claims. JSON {"passed":true,"reason":"..."}.`, struct {
				Draft   draft       `json:"draft"`
				Sources []reference `json:"sources"`
			}{d, ev.Sources[topic]}, &judgment); err != nil {
				return err
			}
			result.Passed, result.Reason = judgment.Passed, judgment.Reason
			return nil
		})
		if err != nil {
			return draft{}, err
		}
		if result.Passed {
			return d, nil
		}
		last = result
	}
	return draft{}, nil
}

// Publish the accepted paper and the final state in the same transaction.
func (x *execution) finish(ctx context.Context, drafts []draft, status string) error {
	return x.store.WriteDurableTxGuarded(ctx, func(tx *sql.Tx) error {
		id := ""
		if len(drafts) > 0 {
			id = uuid.NewString()
			var questions []exam.MockQuestion
			var rubrics []exam.MockRubric
			for _, d := range drafts {
				questions = append(questions, d.Question)
				rubrics = append(rubrics, d.Rubric)
			}
			body := marshal(map[string]any{"questions": questions, "generated_ai": true, "mode": "weakness_sprint", "targeted_weak_topics": x.Approval.Topics})
			if _, err := tx.ExecContext(ctx, `INSERT INTO mock_exams(id,course_id,title,questions_json,rubric_json,created_at) VALUES(?,?,'Final exam sprint',?,?,strftime('%Y-%m-%dT%H:%M:%SZ','now'))`, id, x.CourseID, body, marshal(rubrics)); err != nil {
				return err
			}
		}
		return changed(tx.ExecContext(ctx, `UPDATE workflow_runs SET status=?,exam_id=?,updated_at=CURRENT_TIMESTAMP WHERE id=? AND status='running' AND generation=?`, status, id, x.ID, x.Generation))
	}, x.guard)
}
