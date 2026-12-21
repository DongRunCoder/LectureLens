package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/dongruncoder/lecture-lens/go-core/internal/eval"
)

func (s *Server) registerEvalRoutes() {
	s.mux.HandleFunc("POST /api/v1/evals/run", s.requireAuth(s.handleRunEval))
	s.mux.HandleFunc("GET /api/v1/evals/runs", s.requireAuth(s.handleListEvalRuns))
	s.mux.HandleFunc("GET /api/v1/evals/compare", s.requireAuth(s.handleCompareEvalRuns))
}

func (s *Server) handleRunEval(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var body struct {
		Mode    string `json:"mode"` // offline | workflow | live_judge | golden | golden_ab
		Label   string `json:"label"`
		SkillID string `json:"skill_id"`
		CycleID string `json:"cycle_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "评测参数格式无效。")
		return
	}
	if body.Mode == "golden_ab" {
		a, b, err := s.deps.RSI.ReviewPair(r.Context(), body.CycleID)
		if err != nil {
			goldenError(w, err)
			return
		}
		comparison, err := s.deps.Eval.CompareGolden(r.Context(), a, b, s.deps.Vault)
		if err != nil {
			goldenError(w, err)
			return
		}
		writeJSON(w, 200, comparison)
		return
	}
	if body.Mode == "golden" {
		run, err := s.deps.Eval.RunGolden(r.Context(), body.SkillID, body.Label, s.deps.Vault)
		if err != nil {
			goldenError(w, err)
			return
		}
		writeJSON(w, 200, run)
		return
	}
	run, err := s.deps.Eval.RunSuite(r.Context(), body.Mode, body.Label, body.SkillID, s.deps.Vault)
	if errors.Is(err, eval.ErrEvalSkillNotFound) {
		writeError(w, http.StatusBadRequest, "eval_skill_not_found", err.Error())
		return
	}
	if errors.Is(err, eval.ErrJudgeUnconfigured) {
		writeError(w, http.StatusBadRequest, "judge_unconfigured", err.Error())
		return
	}
	if errors.Is(err, eval.ErrJudgeBalance) {
		writeError(w, http.StatusPaymentRequired, "judge_insufficient_balance", err.Error())
		return
	}
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (s *Server) handleListEvalRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := s.deps.Eval.ListRuns(r.Context(), 25)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (s *Server) handleCompareEvalRuns(w http.ResponseWriter, r *http.Request) {
	idA := r.URL.Query().Get("run_a")
	idB := r.URL.Query().Get("run_b")
	if idA == "" || idB == "" {
		writeError(w, http.StatusBadRequest, "invalid_input", "需要提供 run_a 与 run_b 参数。")
		return
	}
	cmp, err := s.deps.Eval.CompareRuns(r.Context(), idA, idB)
	if errors.Is(err, eval.ErrIncompatibleRuns) {
		writeError(w, http.StatusConflict, "incompatible_eval_runs", err.Error())
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "eval_not_found", "未找到对应的历史评测记录。")
		return
	}
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cmp)
}
