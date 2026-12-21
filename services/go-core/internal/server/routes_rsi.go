package server

import (
	"encoding/json"
	"errors"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"net/http"

	"github.com/dongruncoder/lecture-lens/go-core/internal/rsi"
)

func (s *Server) registerRSIRoutes() {
	s.mux.HandleFunc("GET /api/v1/rsi/accent-candidates", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		items, err := s.deps.RSI.Accents(r.Context(), r.URL.Query().Get("course_id"))
		if err != nil {
			writeRepoError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"candidates": items})
	}))
	for _, action := range []string{"apply", "rollback"} {
		s.mux.HandleFunc("POST /api/v1/rsi/accent-candidates/{id}/"+action, s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Revision int `json:"revision"`
				Restore  int `json:"restore_revision"`
			}
			if r.ContentLength != 0 && json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&body) != nil {
				writeError(w, 400, "invalid_payload", "请求参数无效。")
				return
			}
			err := s.deps.RSI.DecideAccent(r.Context(), r.PathValue("id"), body.Revision, body.Restore, action == "rollback")
			if errors.Is(err, repo.ErrRepairRevisionConflict) {
				writeError(w, 409, "revision_conflict", "规则已更新，请刷新。")
				return
			}
			if err != nil {
				writeRepoError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true})
		}))
	}
	s.mux.HandleFunc("GET /api/v1/rsi/signals", s.requireAuth(s.handleRSISignals))
	s.mux.HandleFunc("POST /api/v1/rsi/evolve", s.requireAuth(s.handleRSIEvolve))
	s.mux.HandleFunc("GET /api/v1/rsi/cycles", s.requireAuth(s.handleRSICycles))
	s.mux.HandleFunc("POST /api/v1/rsi/cycles/{id}/promote", s.requireAuth(s.handleRSIPromote))
	s.mux.HandleFunc("POST /api/v1/rsi/cycles/{id}/rollback", s.requireAuth(s.handleRSIRollback))
	s.mux.HandleFunc("GET /api/v1/rsi/rules", s.requireAuth(s.handleRSIRules))
}

func (s *Server) handleRSISignals(w http.ResponseWriter, r *http.Request) {
	items, err := s.deps.RSI.CollectSignals(r.Context(), 15)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"signals": items})
}

func (s *Server) handleRSIEvolve(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var body rsi.EvolveRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "RSI 进化参数格式无效。")
		return
	}
	body.DeepSeekKey, _ = s.resolveChatKey()
	cycle, err := s.deps.RSI.Evolve(r.Context(), body)
	if err != nil {
		if errors.Is(err, rsi.ErrInvalidTarget) {
			writeError(w, http.StatusBadRequest, "invalid_rsi_target", err.Error())
			return
		}
		if errors.Is(err, rsi.ErrOutdatedCycle) {
			writeError(w, http.StatusConflict, "rsi_conflict", err.Error())
			return
		}
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cycle)
}

func (s *Server) handleRSICycles(w http.ResponseWriter, r *http.Request) {
	items, err := s.deps.RSI.ListCycles(r.Context(), 20)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cycles": items})
}

func (s *Server) handleRSIPromote(w http.ResponseWriter, r *http.Request) {
	cycle, rule, err := s.deps.RSI.PromoteCycle(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, rsi.ErrCycleNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "未找到该 RSI 进化周期。")
			return
		}
		if errors.Is(err, rsi.ErrOutdatedCycle) {
			writeError(w, http.StatusConflict, "rsi_conflict", err.Error())
			return
		}
		if errors.Is(err, rsi.ErrInvalidState) {
			writeError(w, http.StatusConflict, "invalid_state", "该周期当前不可审批。")
			return
		}
		goldenError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cycle": cycle, "rule": rule})
}

func (s *Server) handleRSIRollback(w http.ResponseWriter, r *http.Request) {
	cycle, err := s.deps.RSI.RollbackCycle(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, rsi.ErrCycleNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "未找到该 RSI 进化周期。")
			return
		}
		if errors.Is(err, rsi.ErrOutdatedCycle) {
			writeError(w, http.StatusConflict, "rsi_conflict", "该版本已被替换或缺少可验证的历史快照。")
			return
		}
		if errors.Is(err, rsi.ErrInvalidState) {
			writeError(w, http.StatusConflict, "invalid_state", "该周期当前不可回滚。")
			return
		}
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cycle": cycle})
}

func (s *Server) handleRSIRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.deps.RSI.ListLearnedRules(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules})
}
