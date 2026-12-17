package server

import (
	"encoding/json"
	"net/http"

	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func (s *Server) registerEvalRoutes() {
	s.mux.HandleFunc("POST /api/v1/evals/run", s.requireAuth(s.handleRunEval))
	s.mux.HandleFunc("GET /api/v1/evals/runs", s.requireAuth(s.handleListEvalRuns))
	s.mux.HandleFunc("GET /api/v1/evals/compare", s.requireAuth(s.handleCompareEvalRuns))
}

func (s *Server) handleRunEval(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var body struct {
		Mode    string `json:"mode"` // offline | live_judge
		Label   string `json:"label"`
		SkillID string `json:"skill_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "评测参数格式无效。")
		return
	}
	dsKey, _ := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	run, err := s.deps.Eval.RunSuite(r.Context(), body.Mode, body.Label, body.SkillID, dsKey)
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
	if err != nil {
		writeError(w, http.StatusNotFound, "eval_not_found", "未找到对应的历史评测记录。")
		return
	}
	writeJSON(w, http.StatusOK, cmp)
}
