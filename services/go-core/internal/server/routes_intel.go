package server

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func (s *Server) registerIntelRoutes() {
	s.mux.HandleFunc("POST /api/v1/lectures/{id}/catchup", s.requireAuth(s.handleLectureCatchup))
	s.mux.HandleFunc("POST /api/v1/live/catchup", s.requireAuth(s.handleActiveLiveCatchup))
	s.mux.HandleFunc("GET /api/v1/lectures/{id}/intel", s.requireAuth(s.handleLectureIntel))
}

func (s *Server) runCatchup(w http.ResponseWriter, r *http.Request, lectureID string) {
	lec, err := s.deps.Repo.GetLecture(r.Context(), lectureID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	var body struct {
		WindowMinutes int `json:"window_minutes"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body)
	if body.WindowMinutes <= 0 {
		body.WindowMinutes = 3
	}
	segments, err := s.deps.Repo.ListTranscriptSegments(r.Context(), lec.ID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	dsKey, _ := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	result := s.deps.DeepSeek.Catchup(r.Context(), dsKey, lec.CourseID, lec.ID, body.WindowMinutes, segments)
	if s.deps.Hub != nil {
		s.deps.Hub.Publish("catchup", result)
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleLectureCatchup(w http.ResponseWriter, r *http.Request) {
	s.runCatchup(w, r, r.PathValue("id"))
}

func (s *Server) handleActiveLiveCatchup(w http.ResponseWriter, r *http.Request) {
	sess := s.deps.Hub.Session()
	if sess.LectureID == "" {
		writeError(w, http.StatusBadRequest, "no_active_lecture", "当前没有正在进行的课堂会话，请先在主窗口选择课时。")
		return
	}
	s.runCatchup(w, r, sess.LectureID)
}

func (s *Server) handleLectureIntel(w http.ResponseWriter, r *http.Request) {
	lec, err := s.deps.Repo.GetLecture(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	segments, err := s.deps.Repo.ListTranscriptSegments(r.Context(), lec.ID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	useAI := r.URL.Query().Get("use_ai") == "true"
	dsKey, _ := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	result := s.deps.DeepSeek.BuildOutlineAndRadar(r.Context(), dsKey, lec.CourseID, lec.ID, segments, useAI)
	writeJSON(w, http.StatusOK, result)
}
