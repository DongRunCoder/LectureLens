package workflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

var (
	ErrState   = errors.New("workflow state conflict")
	ErrInput   = errors.New("invalid sprint plan")
	errSandbox = errors.New("sandbox_unavailable")
	errBudget  = errors.New("budget_exhausted")
	errModel   = errors.New("model_unavailable")
	errInvalid = errors.New("invalid_artifact")
)

type Engine struct {
	store   *db.Store
	repo    *repo.Repository
	client  *llm.DeepSeekClient
	vault   *secrets.Vault
	sandbox agent.SandboxRunner
	tracer  *trace.Tracer
}

func New(store *db.Store, client *llm.DeepSeekClient, v *secrets.Vault, sb agent.SandboxRunner) *Engine {
	return &Engine{store, repo.New(store), client, v, sb, trace.NewTracer(store)}
}

type Request struct {
	CourseID string `json:"course_id"`
	Plan
	MaxCost  *float64 `json:"max_cost_usd"`
	MaxCalls *int     `json:"max_llm_calls"`
}

type Plan struct {
	Topics     []string       `json:"focus_topics"`
	Types      map[string]int `json:"question_types"`
	Difficulty string         `json:"difficulty"`
	Notes      string         `json:"notes"`
	Count      int            `json:"question_count"`
	Days       int            `json:"days"`
}

type Run struct {
	ID         string  `json:"run_id"`
	CourseID   string  `json:"course_id"`
	Status     string  `json:"status"`
	Plan       Plan    `json:"plan"`
	Approval   *Plan   `json:"approval,omitempty"`
	MaxCost    float64 `json:"max_cost_usd"`
	MaxCalls   int     `json:"max_llm_calls"`
	Cost       float64 `json:"cost_usd"`
	Calls      int     `json:"llm_calls"`
	ExamID     string  `json:"exam_id,omitempty"`
	Reason     string  `json:"reason,omitempty"`
	Steps      []Step  `json:"steps"`
	Generation int     `json:"-"`
}

type Step struct {
	ID       int64           `json:"id"`
	Name     string          `json:"step"`
	Question int             `json:"question_index"`
	Attempt  int             `json:"attempt"`
	Input    string          `json:"input_summary"`
	Output   json.RawMessage `json:"output"`
	Latency  int64           `json:"latency_ms"`
	Tokens   int64           `json:"tokens"`
	Cost     float64         `json:"cost_usd"`
	TraceID  string          `json:"trace_id"`
}

func marshal(v any) string { b, _ := json.Marshal(v); return string(b) }

func (p *Plan) apply(delta Plan) error {
	if delta.Topics != nil {
		p.Topics = delta.Topics
	}
	if delta.Types != nil {
		p.Types = delta.Types
	}
	if delta.Count != 0 {
		p.Count = delta.Count
	}
	if delta.Days != 0 {
		p.Days = delta.Days
	}
	if delta.Notes != "" {
		p.Notes = delta.Notes
	}
	if delta.Difficulty != "" {
		p.Difficulty = delta.Difficulty
	}
	if p.Count < 1 || p.Count > 20 || p.Days < 1 || p.Days > 30 || len(p.Topics) > 20 || len(p.Notes) > 2000 || len(p.Difficulty) > 60 {
		return ErrInput
	}
	for i, s := range p.Topics {
		p.Topics[i] = strings.TrimSpace(s)
		if p.Topics[i] == "" || len(s) > 240 {
			return ErrInput
		}
	}
	total := 0
	for k, n := range p.Types {
		switch k {
		case "short_answer", "calculation", "proof", "multiple_choice", "true_false":
		default:
			return ErrInput
		}
		if n < 0 || n > 100 {
			return ErrInput
		}
		total += n
	}
	if total == 0 {
		return ErrInput
	}
	return nil
}

// Called only by the owner of the workspace during startup. Unsettled charges
// stay reserved because the provider may already have accepted the request.
func Recover(ctx context.Context, store *db.Store) error {
	return store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE workflow_runs SET status='paused_recovered',updated_at=CURRENT_TIMESTAMP WHERE status='running'`)
		return err
	})
}

func (e *Engine) Get(ctx context.Context, id string) (Run, error) {
	var r Run
	tx, err := e.store.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return r, err
	}
	defer tx.Rollback()
	var input, approval string
	err = tx.QueryRowContext(ctx, `SELECT id,course_id,status,request_json,approval_json,max_cost_usd,max_llm_calls,cost_usd,llm_calls,exam_id,reason,generation FROM workflow_runs WHERE id=?`, id).Scan(&r.ID, &r.CourseID, &r.Status, &input, &approval, &r.MaxCost, &r.MaxCalls, &r.Cost, &r.Calls, &r.ExamID, &r.Reason, &r.Generation)
	if err != nil {
		return r, err
	}
	if err = json.Unmarshal([]byte(input), &r.Plan); err != nil {
		return r, err
	}
	if approval != "" {
		if err = json.Unmarshal([]byte(approval), &r.Approval); err != nil {
			return r, err
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,step,question_index,attempt,input_summary,output_json,latency_ms,tokens,cost_usd,trace_id FROM workflow_steps WHERE run_id=? ORDER BY id`, id)
	if err != nil {
		return r, err
	}
	defer rows.Close()
	r.Steps = []Step{}
	for rows.Next() {
		var s Step
		var data string
		if err = rows.Scan(&s.ID, &s.Name, &s.Question, &s.Attempt, &s.Input, &data, &s.Latency, &s.Tokens, &s.Cost, &s.TraceID); err != nil {
			return r, err
		}
		s.Output = json.RawMessage(data)
		r.Steps = append(r.Steps, s)
	}
	return r, rows.Err()
}

func (e *Engine) Start(ctx context.Context, q Request) (string, error) {
	p := Plan{Count: 5, Days: 5, Difficulty: "medium", Types: map[string]int{"short_answer": 1}}
	if err := p.apply(q.Plan); err != nil {
		return "", err
	}
	cost, calls := .15, 25
	if q.MaxCost != nil {
		cost = *q.MaxCost
	}
	if q.MaxCalls != nil {
		calls = *q.MaxCalls
	}
	if cost < 0 || calls < 0 || q.CourseID == "" {
		return "", ErrInput
	}
	if _, err := e.repo.GetCourse(ctx, q.CourseID); err != nil {
		return "", err
	}
	id := uuid.NewString()
	err := e.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO workflow_runs(id,course_id,status,request_json,max_cost_usd,max_llm_calls)VALUES(?,?,'running',?,?,?)`, id, q.CourseID, e.clean(marshal(p)), cost, calls)
		return err
	})
	if err == nil {
		go e.run(id, 1)
	}
	return id, err
}

func (e *Engine) clean(s string) string {
	return llm.ScrubSecrets(e.vault.Redact(s))
}

func (e *Engine) Approve(ctx context.Context, id string, delta Plan) error {
	r, err := e.Get(ctx, id)
	if err != nil {
		return err
	}
	if r.Status != "waiting_approval" || len(r.Steps) == 0 {
		return ErrState
	}
	var p Plan
	if json.Unmarshal(r.Steps[0].Output, &p) != nil || p.apply(delta) != nil || len(p.Topics) == 0 {
		return ErrInput
	}
	return e.launch(ctx, r, e.clean(marshal(p)))
}

func (e *Engine) Resume(ctx context.Context, id string) error {
	r, err := e.Get(ctx, id)
	if err != nil {
		return err
	}
	if r.Status != "paused_recovered" && r.Status != "paused" {
		return ErrState
	}
	return e.launch(ctx, r, "")
}

func (e *Engine) launch(ctx context.Context, r Run, approval string) error {
	err := e.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		return changed(tx.ExecContext(ctx, `UPDATE workflow_runs SET status='running',generation=generation+1,reason='',approval_json=COALESCE(NULLIF(?,''),approval_json),updated_at=CURRENT_TIMESTAMP WHERE id=? AND status=? AND generation=?`, approval, r.ID, r.Status, r.Generation))
	})
	if err == nil {
		go e.run(r.ID, r.Generation+1)
	}
	return err
}

func changed(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return ErrState
	}
	return err
}

type execution struct {
	*Engine
	Run
	revision uint64
}

func (e *Engine) run(id string, generation int) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	r, err := e.Get(ctx, id)
	if err != nil || r.Status != "running" || generation != r.Generation {
		return
	}
	x := execution{e, r, e.vault.ChatRevision()}
	if err = x.execute(ctx); err != nil {
		status, reason := "paused", "interrupted"
		switch {
		case repo.SpendPause(err) != "":
			reason = repo.SpendPause(err)
		case errors.Is(err, errBudget):
			status, reason = "budget_exhausted", "budget_exhausted"
		case errors.Is(err, errSandbox):
			reason = "sandbox_unavailable"
		case errors.Is(err, errModel):
			reason = "model_unavailable"
		case errors.Is(err, errInvalid):
			reason = "invalid_artifact"
		}
		stop, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_ = e.store.WriteDurableTx(stop, func(tx *sql.Tx) error {
			return changed(tx.ExecContext(stop, `UPDATE workflow_runs SET status=?,reason=?,updated_at=CURRENT_TIMESTAMP WHERE id=? AND generation=? AND status='running'`, status, reason, id, generation))
		})
	}
}
