package server

import (
	"encoding/json"
	"fmt"
	"github.com/dongruncoder/lecture-lens/go-core/internal/fsatomic"
	"github.com/dongruncoder/lecture-lens/go-core/internal/models"
	"net/http"
	"os"
	"path/filepath"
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
	path := filepath.Join(s.deps.DataDir, "asr-preference.json")
	var pref asrPreference
	if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &pref) == nil && pref.valid() {
		s.asrSetting = pref
	}
	s.mux.HandleFunc("GET /api/v1/models/asr", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, s.localASRStatus())
	}))
	s.mux.HandleFunc("PUT /api/v1/models/asr", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		var next asrPreference
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&next) != nil || !next.valid() {
			writeError(w, 400, "invalid_asr_preference", "语言与本地模型不兼容。")
			return
		}
		if err := s.saveASRPreference(path, next); err != nil {
			writeError(w, 500, "asr_preference_failed", "无法保存本地模型设置。")
			return
		}
		s.RetryOfflineAudio()
		writeJSON(w, 200, s.localASRStatus())
	}))
	s.mux.HandleFunc("GET /api/v1/models/catalog", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		items, mirrors := m.Catalog()
		writeJSON(w, 200, map[string]any{"models": items, "mirrors": mirrors, "asr": s.localASRStatus()})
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

type asrPreference struct {
	Language string `json:"language"`
	Model    string `json:"model_id"`
}
type asrStatus struct {
	languageHint string
	asrPreference
	PackageReady bool   `json:"package_ready"`
	Ready        bool   `json:"model_ready"`
	VAD          bool   `json:"live_ready"`
	Effective    string `json:"effective_model"`
}

func (p asrPreference) valid() bool {
	if p.Language != "en" && p.Language != "zh" && p.Language != "auto" {
		return false
	}
	return p.Model == "" || p.Model == "whisper-large-v3-turbo-int8" || p.Language == "en" && p.Model == "whisper-small.en-int8"
}
func (s *Server) saveASRPreference(path string, next asrPreference) error {
	s.asrSettingMu.Lock()
	defer s.asrSettingMu.Unlock()
	data, _ := json.Marshal(next)
	tmp, err := os.CreateTemp(filepath.Dir(path), "asr-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err := fsatomic.Move(tmp.Name(), path, true); err != nil {
		return err
	}
	s.asrSetting = next
	return nil
}
func (s *Server) localASRStatus() asrStatus {
	s.asrSettingMu.Lock()
	st := asrStatus{asrPreference: s.asrSetting}
	s.asrSettingMu.Unlock()
	st.languageHint = st.Language
	if st.Language == "" {
		st.Language = "en"
	}
	if s.deps.Worker == nil {
		return st
	}
	caps := s.deps.Worker.Status().Capabilities
	st.PackageReady = caps["faster_whisper"]
	if s.models == nil || !st.PackageReady {
		return st
	}
	items, _ := s.models.Catalog()
	for _, item := range items {
		if !item.Installed || (st.Model != "" && st.Model != item.ID) || !(asrPreference{st.Language, item.ID}).valid() {
			continue
		}
		st.Effective = item.ID
		st.Ready = true
		st.VAD = caps["local_vad"]
		break
	}
	return st
}
