package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/dongruncoder/lecture-lens/go-core/internal/eval"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rsi"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

func (s *Server) registerGolden() {
	if s.deps.Eval == nil {
		return
	}
	s.mux.HandleFunc("POST /api/v1/evals/golden", s.requireAuth(s.createGolden))
	s.mux.HandleFunc("GET /api/v1/evals/golden", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		cases, err := s.deps.Eval.ListGolden(r.Context(), q.Get("course_id"), q.Get("skill_id"))
		if err != nil {
			goldenError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"cases": cases})
	}))
	remove := s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if id == "" {
			id = r.URL.Query().Get("id")
		}
		if id == "" {
			var body struct {
				ID string `json:"id"`
			}
			_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&body)
			id = body.ID
		}
		if err := s.deps.Eval.DeleteGolden(r.Context(), id); err != nil {
			goldenError(w, err)
			return
		}
		writeJSON(w, 200, map[string]bool{"deleted": true})
	})
	s.mux.HandleFunc("DELETE /api/v1/evals/golden", remove)
	s.mux.HandleFunc("DELETE /api/v1/evals/golden/{id}", remove)
	export := s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		data, err := s.deps.Eval.OTel(r.Context(), r.PathValue("runId"))
		if err != nil {
			goldenError(w, err)
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="lecture-lens-otel.json"`)
		writeJSON(w, 200, data)
	})
	s.mux.HandleFunc("GET /api/v1/agent/traces/{runId}/otel", export)
	s.mux.HandleFunc("GET /api/v1/evals/runs/{runId}/otel", export)
}

func (s *Server) createGolden(w http.ResponseWriter, r *http.Request) {
	var body struct {
		eval.GoldenInput
		RunID    string          `json:"run_id"`
		Trace    string          `json:"trace_id"`
		Expected json.RawMessage `json:"expected_scalar_or_rubric"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body) != nil {
		goldenError(w, eval.ErrGoldenInput)
		return
	}
	q := body.GoldenInput
	if q.TraceID == "" {
		q.TraceID = body.RunID
	}
	if q.TraceID == "" {
		q.TraceID = body.Trace
	}
	if len(body.Expected) > 0 && string(body.Expected) != "null" {
		if json.Unmarshal(body.Expected, &q.Expected) != nil {
			q.Expected = string(body.Expected)
		}
	}
	g, err := s.deps.Eval.AddGolden(r.Context(), q, s.deps.Vault)
	if err != nil {
		goldenError(w, err)
		return
	}
	writeJSON(w, 201, g)
}

func goldenError(w http.ResponseWriter, err error) {
	var regression *eval.RegressionError
	switch {
	case errors.As(err, &regression):
		writeJSON(w, 409, map[string]any{"error": map[string]string{"code": "golden_regression", "message": err.Error()}, "comparison": regression.Comparison})
	case errors.Is(err, eval.ErrGoldenInput), errors.Is(err, eval.ErrEvalSkillNotFound):
		writeError(w, 400, "invalid_golden", err.Error())
	case errors.Is(err, eval.ErrGoldenEmpty), errors.Is(err, eval.ErrIncomplete), errors.Is(err, eval.ErrJudgeUnconfigured):
		writeError(w, 409, "golden_unavailable", err.Error())
	case errors.Is(err, rsi.ErrInvalidState), errors.Is(err, rsi.ErrOutdatedCycle):
		writeError(w, 409, "rsi_conflict", err.Error())
	case errors.Is(err, rsi.ErrCycleNotFound), errors.Is(err, sql.ErrNoRows), errors.Is(err, trace.ErrRunNotFound):
		writeError(w, 404, "golden_not_found", "找不到用例或来源记录。")
	default:
		writeRepoError(w, err)
	}
}
