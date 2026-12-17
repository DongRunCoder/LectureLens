package server

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/dongruncoder/lecture-lens/go-core/internal/rsi"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func (s *Server) registerRSIRoutes() {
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
	body.DeepSeekKey, _ = s.deps.Vault.Get(secrets.ProviderDeepSeek)
	cycle, err := s.deps.RSI.Evolve(r.Context(), body)
	if err != nil {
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
		if errors.Is(err, rsi.ErrInvalidState) {
			writeError(w, http.StatusBadRequest, "invalid_state", err.Error())
			return
		}
		writeRepoError(w, err)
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
		if errors.Is(err, rsi.ErrInvalidState) {
			writeError(w, http.StatusBadRequest, "invalid_state", err.Error())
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
