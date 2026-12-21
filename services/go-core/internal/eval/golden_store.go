package eval

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/exam"
	"github.com/dongruncoder/lecture-lens/go-core/internal/grounding"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

var (
	ErrGoldenInput = errors.New("黄金用例必须包含同一课程的输入与参考答案，或有效的交互记录。")
	ErrGoldenEmpty = errors.New("请先为该学科添加黄金用例。")
	ErrIncomplete  = errors.New("回归评测未完成，请检查模型、证据和验算服务。")
)

type GoldenInput struct {
	CourseID  string          `json:"course_id"`
	SkillID   string          `json:"skill_id"`
	TraceID   string          `json:"trace_run_id"`
	MessageID string          `json:"message_id"`
	SegmentID string          `json:"segment_id"`
	AttemptID string          `json:"attempt_id"`
	Input     json.RawMessage `json:"input_context"`
	Citations []string        `json:"expected_citations"`
	Tools     []string        `json:"expected_tool_calls"`
	Expected  string          `json:"expected_scalar_or_rubric"`
}

type GoldenCase struct {
	ID        string          `json:"id"`
	CourseID  string          `json:"course_id"`
	SkillID   string          `json:"skill_id"`
	Source    string          `json:"source_kind"`
	SourceID  string          `json:"source_id"`
	Input     json.RawMessage `json:"input_context"`
	Citations []string        `json:"expected_citations"`
	Tools     []string        `json:"expected_tool_calls"`
	Expected  string          `json:"expected_scalar_or_rubric"`
	Created   string          `json:"created_at"`
}

func encode(v any) string { data, _ := json.Marshal(v); return string(data) }

func (h *Harness) AddGolden(ctx context.Context, q GoldenInput, v *secrets.Vault) (GoldenCase, error) {
	g := GoldenCase{ID: genEvalID(), Created: time.Now().UTC().Format(time.RFC3339Nano), Source: "qa"}
	sources := 0
	for _, id := range []string{q.TraceID, q.MessageID, q.SegmentID, q.AttemptID} {
		if id != "" {
			sources++
		}
	}
	if sources > 1 {
		return GoldenCase{}, ErrGoldenInput
	}
	var err error
	switch {
	case q.MessageID != "":
		err = h.fromTutor(ctx, &g, q.MessageID)
	case q.SegmentID != "":
		g.Source, g.SourceID = "repair", q.SegmentID
		var raw string
		err = h.store.DB().QueryRowContext(ctx, `SELECT l.course_id,s.raw_text,s.repaired_text FROM transcript_segments s JOIN lectures l ON l.id=s.lecture_id WHERE s.id=? AND s.is_user_verified=1`, q.SegmentID).Scan(&g.CourseID, &raw, &g.Expected)
		g.Input = json.RawMessage(encode(map[string]string{"task": "repair transcript", "raw_text": raw}))
	case q.AttemptID != "":
		err = h.fromAttempt(ctx, &g, q.AttemptID)
	case q.TraceID != "":
		err = h.fromTrace(ctx, &g, q.TraceID)
	default:
		g.CourseID = q.CourseID
		g.Input = q.Input
	}
	if err != nil {
		return GoldenCase{}, err
	}
	if g.CourseID == "" || q.CourseID != "" && q.CourseID != g.CourseID {
		return GoldenCase{}, ErrGoldenInput
	}
	course, err := repo.New(h.store).GetCourse(ctx, g.CourseID)
	if err != nil {
		return GoldenCase{}, err
	}
	if g.SkillID == "" {
		g.SkillID = course.SkillID
	}
	if g.SkillID == "" {
		g.SkillID = "general-academic"
	}
	if q.SkillID != "" && q.SkillID != g.SkillID {
		return GoldenCase{}, ErrGoldenInput
	}
	if q.Expected != "" {
		g.Expected = q.Expected
	}
	if q.Citations != nil {
		g.Citations = q.Citations
	} else if len(g.Citations) == 0 {
		g.Citations = grounding.InlineCitations(g.Expected)
	}
	if q.Tools != nil {
		g.Tools = q.Tools
	}
	if g.Tools == nil {
		g.Tools = []string{}
	}
	if g.Citations == nil {
		g.Citations = []string{}
	}
	if !json.Valid(g.Input) || len(g.Input) > 16384 || len(g.Input) == 0 || string(g.Input) == "null" || string(g.Input) == `""` || strings.TrimSpace(g.Expected) == "" || len(g.Expected) > 16384 || len(g.Tools) > 16 {
		return GoldenCase{}, ErrGoldenInput
	}
	clean := func(s string) string { return llm.ScrubSecrets(v.Redact(s)) }
	g.Expected = clean(g.Expected)
	g.Input = json.RawMessage(clean(string(g.Input)))
	for _, list := range [][]string{g.Tools, g.Citations} {
		for i, s := range list {
			list[i] = clean(s)
		}
	}
	if !json.Valid(g.Input) {
		return GoldenCase{}, ErrGoldenInput
	}
	err = h.store.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO eval_golden_cases (id,course_id,skill_id,source_kind,source_id,input_context,expected_citations,expected_tool_calls,expected_scalar_or_rubric,created_at) VALUES (?,?,?,?,?,?,?,?,?,?)`, g.ID, g.CourseID, g.SkillID, g.Source, g.SourceID, string(g.Input), encode(g.Citations), encode(g.Tools), g.Expected, g.Created)
		return err
	})
	return g, err
}

func (h *Harness) fromTutor(ctx context.Context, g *GoldenCase, id string) error {
	g.Source, g.SourceID = "tutor", id
	var question, topic, citations, traceID string
	err := h.store.DB().QueryRowContext(ctx, `SELECT s.course_id,s.skill_id,s.topic,m.content,m.citations_json,m.trace_run_id,
 (SELECT u.content FROM tutor_messages u WHERE u.session_id=m.session_id AND u.role='user' AND u.rowid<m.rowid ORDER BY u.rowid DESC LIMIT 1)
 FROM tutor_messages m JOIN tutor_sessions s ON s.id=m.session_id WHERE m.id=? AND m.role='assistant'`, id).Scan(&g.CourseID, &g.SkillID, &topic, &g.Expected, &citations, &traceID, &question)
	if err != nil {
		return err
	}
	g.Input = json.RawMessage(encode(map[string]string{"topic": topic, "question": question}))
	var hits []repo.KnowledgeHit
	if err = json.Unmarshal([]byte(citations), &hits); err != nil {
		return err
	}
	for _, hit := range hits {
		g.Citations = append(g.Citations, hit.Citation)
	}
	if traceID != "" {
		if d, e := h.tracer.GetRunDetail(ctx, traceID); e == nil && d.Run.CourseID == g.CourseID {
			g.Tools = observedTools(d.Spans)
		}
	}
	return nil
}

func observedTools(spans []trace.Span) []string {
	var tools []string
	for _, sp := range spans {
		if sp.Status != "ok" {
			continue
		}
		switch sp.SpanType {
		case "tool":
			tools = append(tools, sp.Name)
		case "retrieval":
			tools = append(tools, "hybrid_search")
		case "sandbox":
			tools = append(tools, "run_python_verify")
		}
	}
	return tools
}

func (h *Harness) fromTrace(ctx context.Context, g *GoldenCase, id string) error {
	d, err := h.tracer.GetRunDetail(ctx, id)
	if err != nil {
		return err
	}
	var message string
	err = h.store.DB().QueryRowContext(ctx, `SELECT id FROM tutor_messages WHERE role='assistant' AND trace_run_id=?`, id).Scan(&message)
	if err == nil {
		return h.fromTutor(ctx, g, message)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	g.Source, g.SourceID = "trace", id
	g.CourseID, g.SkillID = d.Run.CourseID, d.Run.SkillID
	g.Input = json.RawMessage(encode(d.Run.InputSummary))
	g.Expected = d.Run.OutputSummary
	g.Tools = observedTools(d.Spans)
	for _, span := range d.Spans {
		if span.SpanType == "answer" {
			var result struct {
				Question  string
				Answer    string
				Citations []string
			}
			if err := json.Unmarshal([]byte(span.OutputJSON), &result); err != nil {
				return ErrGoldenInput
			}
			g.Input = json.RawMessage(encode(result.Question))
			g.Expected = result.Answer
			g.Citations = result.Citations
		}
	}
	return nil
}

func (h *Harness) fromAttempt(ctx context.Context, g *GoldenCase, id string) error {
	g.Source, g.SourceID = "grading", id
	var examID, qID, student, feedback, outcome, code string
	err := h.store.DB().QueryRowContext(ctx, `SELECT course_id,mock_exam_id,question_id,user_answer,ai_feedback,outcome,codeact_status FROM practice_attempts WHERE id=?`, id).Scan(&g.CourseID, &examID, &qID, &student, &feedback, &outcome, &code)
	if err != nil {
		return err
	}
	m, err := repo.New(h.store).GetMockExam(ctx, examID)
	if err != nil {
		return err
	}
	if m.CourseID != g.CourseID {
		return ErrGoldenInput
	}
	view := exam.DecodeMockExamView(m, nil)
	for _, q := range view.Questions {
		if q.ID == qID {
			g.Input = json.RawMessage(encode(map[string]string{"task": "grade", "question": q.PromptEn, "student_answer": student}))
			g.Expected = fmt.Sprintf("%s %s", outcome, feedback)
			for _, rubric := range view.Rubric {
				if rubric.QuestionID == qID {
					g.Expected += " " + rubric.AnswerSummary
				}
			}
			if code == "matched" || code == "mismatched" {
				g.Tools = []string{"run_python_verify"}
			}
			return nil
		}
	}
	return ErrGoldenInput
}

func (h *Harness) ListGolden(ctx context.Context, course, skill string) ([]GoldenCase, error) {
	rows, err := h.store.DB().QueryContext(ctx, `SELECT id,course_id,skill_id,source_kind,source_id,input_context,expected_citations,expected_tool_calls,expected_scalar_or_rubric,created_at FROM eval_golden_cases WHERE (?='' OR course_id=?) AND (?='' OR skill_id=?) ORDER BY id`, course, course, skill, skill)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GoldenCase{}
	for rows.Next() {
		var g GoldenCase
		var input, a, b string
		if err := rows.Scan(&g.ID, &g.CourseID, &g.SkillID, &g.Source, &g.SourceID, &input, &a, &b, &g.Expected, &g.Created); err != nil {
			return nil, err
		}
		g.Input = json.RawMessage(input)
		if !json.Valid(g.Input) || json.Unmarshal([]byte(a), &g.Citations) != nil || json.Unmarshal([]byte(b), &g.Tools) != nil {
			return nil, ErrGoldenInput
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (h *Harness) DeleteGolden(ctx context.Context, id string) error {
	if id == "" {
		return ErrGoldenInput
	}
	return h.store.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM eval_golden_cases WHERE id=?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return sql.ErrNoRows
		}
		return nil
	})
}
