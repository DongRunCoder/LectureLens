package trace

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
)

var (
	ErrRunNotFound = errors.New("trace run not found")
	reSecretToken  = regexp.MustCompile(`(?i)(sk-[a-z0-9_-]{8,}|bearer\s+[a-z0-9._-]{12,})`)
)

type Run struct {
	CacheHitRatio  float64 `json:"cache_hit_ratio"`
	ID             string  `json:"id"`
	AgentType      string  `json:"agent_type"`
	CourseID       string  `json:"course_id"`
	SkillID        string  `json:"skill_id"`
	InputSummary   string  `json:"input_summary"`
	OutputSummary  string  `json:"output_summary"`
	Status         string  `json:"status"`
	TotalSteps     int     `json:"total_steps"`
	TotalTokens    int64   `json:"total_tokens"`
	CacheHitTokens int64   `json:"cache_hit_tokens"`
	EstimatedCost  float64 `json:"estimated_cost"`
	LatencyMS      int64   `json:"latency_ms"`
	CreatedAt      string  `json:"created_at"`
}

type Span struct {
	ID           string `json:"id"`
	RunID        string `json:"run_id"`
	ParentSpanID string `json:"parent_span_id,omitempty"`
	SeqIndex     int    `json:"seq_index"`
	SpanType     string `json:"span_type"` // plan | llm | tool | retrieval | sandbox | verify | memory
	Name         string `json:"name"`
	InputJSON    string `json:"input_json"`
	OutputJSON   string `json:"output_json"`
	Status       string `json:"status"`
	Tokens       int64  `json:"tokens"`
	LatencyMS    int64  `json:"latency_ms"`
	CreatedAt    string `json:"created_at"`
}

type RunDetail struct {
	Calls []Call `json:"calls"`
	Run   Run    `json:"run"`
	Spans []Span `json:"spans"`
}

type Tracer struct {
	store  *db.Store
	redact func(string) string
}

func (t *Tracer) SetRedactor(fn func(string) string) { t.redact = fn }
func (t *Tracer) clean(s string) string {
	if t != nil && t.redact != nil {
		return t.redact(s)
	}
	return s
}
func (ar *ActiveRun) RecordAnswer(ctx context.Context, question, answer string, labels []string) {
	if ar == nil {
		return
	}
	span := ar.StartSpan("answer", "final_answer", "", nil)
	span.End(ctx, "ok", map[string]any{"question": ar.tracer.clean(question), "answer": ar.tracer.clean(answer), "citations": labels}, 0)
}

func NewTracer(store *db.Store) *Tracer {
	return &Tracer{store: store}
}

type ActiveRun struct {
	tracer    *Tracer
	run       Run
	startedAt time.Time
	mu        sync.Mutex
	seq       int
}

type ActiveSpan struct {
	parent    *ActiveRun
	span      Span
	startedAt time.Time
}

func (t *Tracer) StartRun(ctx context.Context, agentType, courseID, skillID, inputSummary string) *ActiveRun {
	now := time.Now().UTC()
	r := Run{
		ID:           genID(),
		AgentType:    strings.TrimSpace(agentType),
		CourseID:     strings.TrimSpace(courseID),
		SkillID:      strings.TrimSpace(skillID),
		InputSummary: truncateSanitized(t.clean(inputSummary), 400),
		Status:       "running",
		CreatedAt:    now.Format(time.RFC3339),
	}
	if t != nil && t.store != nil {
		_ = t.store.WriteTx(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `
				INSERT INTO agent_runs
				(id, agent_type, course_id, skill_id, input_summary, output_summary, status, total_steps, total_tokens, cache_hit_tokens, estimated_cost, latency_ms, created_at)
				VALUES (?, ?, ?, ?, ?, '', ?, 0, 0, 0, 0, 0, ?)`,
				r.ID, r.AgentType, r.CourseID, r.SkillID, r.InputSummary, r.Status, r.CreatedAt)
			return err
		})
	}
	return &ActiveRun{tracer: t, run: r, startedAt: now}
}

func (ar *ActiveRun) ID() string {
	if ar == nil {
		return ""
	}
	return ar.run.ID
}

func (ar *ActiveRun) AddUsage(tokens, cacheHit int64, cost float64) {
	if ar == nil {
		return
	}
	ar.mu.Lock()
	ar.run.TotalTokens += tokens
	ar.run.CacheHitTokens += cacheHit
	ar.run.EstimatedCost += cost
	ar.mu.Unlock()
}

func (ar *ActiveRun) StartSpan(spanType, name, parentSpanID string, input any) *ActiveSpan {
	if ar == nil {
		return &ActiveSpan{}
	}
	ar.mu.Lock()
	ar.seq++
	seq := ar.seq
	ar.run.TotalSteps = seq
	ar.mu.Unlock()
	now := time.Now().UTC()
	return &ActiveSpan{
		parent: ar,
		span: Span{
			ID:           genID(),
			RunID:        ar.run.ID,
			ParentSpanID: parentSpanID,
			SeqIndex:     seq,
			SpanType:     spanType,
			Name:         name,
			InputJSON:    marshalSanitized(input, 4096),
			OutputJSON:   "{}",
			Status:       "running",
			CreatedAt:    now.Format(time.RFC3339),
		},
		startedAt: now,
	}
}

func (as *ActiveSpan) ID() string {
	if as == nil {
		return ""
	}
	return as.span.ID
}

func (as *ActiveSpan) End(ctx context.Context, status string, output any, tokens int64) {
	if as == nil || as.parent == nil {
		return
	}
	if status == "" {
		status = "ok"
	}
	as.span.Status = status
	limit := 6144
	if as.span.SpanType == "answer" {
		limit = 64 << 10
	}
	as.span.OutputJSON = marshalSanitized(output, limit)
	as.span.Tokens = tokens
	as.span.LatencyMS = time.Since(as.startedAt).Milliseconds()
	if as.parent.tracer != nil && as.parent.tracer.store != nil {
		_ = as.parent.tracer.store.WriteTx(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `
				INSERT INTO agent_spans
				(id, run_id, parent_span_id, seq_index, span_type, name, input_json, output_json, status, tokens, latency_ms, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				as.span.ID, as.span.RunID, as.span.ParentSpanID, as.span.SeqIndex, as.span.SpanType,
				as.span.Name, as.span.InputJSON, as.span.OutputJSON, as.span.Status,
				as.span.Tokens, as.span.LatencyMS, as.span.CreatedAt)
			return err
		})
	}
}

func (ar *ActiveRun) Finish(ctx context.Context, status, outputSummary string) Run {
	if ar == nil {
		return Run{}
	}
	if status == "" {
		status = "ok"
	}
	ar.mu.Lock()
	ar.run.Status = status
	ar.run.OutputSummary = truncateSanitized(ar.tracer.clean(outputSummary), 500)
	ar.run.LatencyMS = time.Since(ar.startedAt).Milliseconds()
	snap := ar.run
	ar.mu.Unlock()

	if ar.tracer != nil && ar.tracer.store != nil {
		_ = ar.tracer.store.WriteTx(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `
				UPDATE agent_runs
				SET output_summary = ?, status = ?, total_steps = ?, total_tokens = ?,
				    cache_hit_tokens = ?, estimated_cost = ?, latency_ms = ?
				WHERE id = ?`,
				snap.OutputSummary, snap.Status, snap.TotalSteps, snap.TotalTokens,
				snap.CacheHitTokens, snap.EstimatedCost, snap.LatencyMS, snap.ID)
			return err
		})
	}
	return snap
}

func (t *Tracer) ListRuns(ctx context.Context, courseID, agentType string, limit int) ([]Run, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	query := `
		SELECT id, agent_type, course_id, skill_id, input_summary, output_summary,
		       status, total_steps, total_tokens, cache_hit_tokens, estimated_cost, latency_ms, created_at,
 COALESCE((SELECT SUM(cache_hit_ratio*prompt_tokens)/NULLIF(SUM(prompt_tokens),0)
 FROM agent_traces WHERE run_id=agent_runs.id),0)
 FROM agent_runs WHERE 1=1`
	args := make([]any, 0, 3)
	if strings.TrimSpace(courseID) != "" {
		query += ` AND course_id = ?`
		args = append(args, strings.TrimSpace(courseID))
	}
	if strings.TrimSpace(agentType) != "" {
		query += ` AND agent_type = ?`
		args = append(args, strings.TrimSpace(agentType))
	}
	query += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)

	rows, err := t.store.DB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Run, 0)
	for rows.Next() {
		var r Run
		if err := rows.Scan(
			&r.ID, &r.AgentType, &r.CourseID, &r.SkillID, &r.InputSummary, &r.OutputSummary,
			&r.Status, &r.TotalSteps, &r.TotalTokens, &r.CacheHitTokens, &r.EstimatedCost, &r.LatencyMS, &r.CreatedAt, &r.CacheHitRatio,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (t *Tracer) GetRunDetail(ctx context.Context, runID string) (RunDetail, error) {
	var r Run
	err := t.store.DB().QueryRowContext(ctx, `
		SELECT id, agent_type, course_id, skill_id, input_summary, output_summary,
		       status, total_steps, total_tokens, cache_hit_tokens, estimated_cost, latency_ms, created_at,
 COALESCE((SELECT SUM(cache_hit_ratio*prompt_tokens)/NULLIF(SUM(prompt_tokens),0)
 FROM agent_traces WHERE run_id=agent_runs.id),0)
 FROM agent_runs WHERE id = ?`, runID).Scan(
		&r.ID, &r.AgentType, &r.CourseID, &r.SkillID, &r.InputSummary, &r.OutputSummary,
		&r.Status, &r.TotalSteps, &r.TotalTokens, &r.CacheHitTokens, &r.EstimatedCost, &r.LatencyMS, &r.CreatedAt, &r.CacheHitRatio,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return RunDetail{}, ErrRunNotFound
	}
	if err != nil {
		return RunDetail{}, err
	}
	rows, err := t.store.DB().QueryContext(ctx, `
		SELECT id, run_id, parent_span_id, seq_index, span_type, name,
		       input_json, output_json, status, tokens, latency_ms, created_at
		FROM agent_spans WHERE run_id = ? ORDER BY seq_index ASC, created_at ASC`, runID)
	if err != nil {
		return RunDetail{}, err
	}
	defer rows.Close()
	spans := make([]Span, 0)
	for rows.Next() {
		var sp Span
		if err := rows.Scan(
			&sp.ID, &sp.RunID, &sp.ParentSpanID, &sp.SeqIndex, &sp.SpanType, &sp.Name,
			&sp.InputJSON, &sp.OutputJSON, &sp.Status, &sp.Tokens, &sp.LatencyMS, &sp.CreatedAt,
		); err != nil {
			return RunDetail{}, err
		}
		spans = append(spans, sp)
	}
	if err := rows.Err(); err != nil {
		return RunDetail{}, err
	}
	calls, err := t.calls(ctx, runID)
	return RunDetail{Run: r, Spans: spans, Calls: calls}, err
}

func marshalSanitized(v any, maxBytes int) string {
	if v == nil {
		return "{}"
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	s := reSecretToken.ReplaceAllString(string(b), "[REDACTED]")
	if len(s) > maxBytes {
		return `{"omitted":true}`
	}
	return s
}

func truncateSanitized(s string, maxRunes int) string {
	clean := reSecretToken.ReplaceAllString(strings.TrimSpace(s), "[REDACTED]")
	r := []rune(clean)
	if len(r) > maxRunes {
		return string(r[:maxRunes]) + "…"
	}
	return clean
}

func genID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
