package server

import (
	"encoding/json"
	"fmt"
	"github.com/dongruncoder/lecture-lens/go-core/internal/models"
	"net/http"
	"time"
)

func (s *Server) registerModels() {
	if s.deps.DataDir == "" || s.deps.Vault == nil {
		return
	}
	m, err := models.New(s.deps.DataDir, s.deps.Vault.Transport(), s.RetryOfflineAudio)
	if err != nil {
		return
	}
	s.models = m
	s.mux.HandleFunc("GET /api/v1/models/catalog", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		items, mirrors := m.Catalog()
		writeJSON(w, 200, map[string]any{"models": items, "mirrors": mirrors})
	}))
	for pattern, action := range map[string]func(string) error{
		"POST /api/v1/models/{id}/download": m.Start, "POST /api/v1/models/{id}/cancel": m.Cancel, "DELETE /api/v1/models/{id}": m.Delete} {
		s.mux.HandleFunc(pattern, s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("id")
			if err := action(id); err != nil {
				writeError(w, 400, "model_unavailable", "无法操作该模型。")
				return
			}
			status := 200
			if pattern == "POST /api/v1/models/{id}/download" {
				status = 202
			}
			writeJSON(w, status, map[string]any{"id": id, "ok": true})
		}))
	}
	s.mux.HandleFunc("GET /api/v1/models/events", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		f, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "stream unavailable", 500)
			return
		}
		ch, unsubscribe := m.Subscribe()
		defer unsubscribe()
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		send := func(p models.Progress) {
			data, _ := json.Marshal(p)
			fmt.Fprintf(w, "event: progress\ndata: %s\n\n", data)
			f.Flush()
		}
		items, _ := m.Catalog()
		for _, p := range items {
			send(p)
		}
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-tick.C:
				fmt.Fprint(w, ": ping\n\n")
				f.Flush()
			case p := <-ch:
				send(p)
			}
		}
	}))
}
