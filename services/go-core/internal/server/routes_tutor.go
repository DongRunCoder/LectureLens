package server

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/memory"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func (s *Server) registerTutorAndMemoryRoutes() {
	s.mux.HandleFunc("GET /api/v1/courses/{courseId}/memory", s.requireAuth(s.handleGetCourseMemory))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/memory", s.requireAuth(s.handleAddCourseMemory))
	s.mux.HandleFunc("DELETE /api/v1/memory/{id}", s.requireAuth(s.handleDeleteMemory))

	s.mux.HandleFunc("GET /api/v1/courses/{courseId}/tutor/sessions", s.requireAuth(s.handleListTutorSessions))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/tutor/sessions", s.requireAuth(s.handleCreateTutorSession))
	s.mux.HandleFunc("GET /api/v1/tutor/sessions/{sessionId}", s.requireAuth(s.handleGetTutorSession))
	s.mux.HandleFunc("POST /api/v1/tutor/sessions/{sessionId}/messages", s.requireAuth(s.handleSendTutorTurn))
	s.mux.HandleFunc("POST /api/v1/tutor/sessions/{sessionId}/complete", s.requireAuth(s.handleCompleteTutorSession))
}

func (s *Server) handleGetCourseMemory(w http.ResponseWriter, r *http.Request) {
	courseID := r.PathValue("courseId")
	memories, err := s.deps.Memory.Recall(r.Context(), courseID, 20)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	mastery, err := s.deps.Repo.ListTopicMastery(r.Context(), courseID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	dueCount := 0
	for _, m := range mastery {
		if m.DueForReview {
			dueCount++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"memories":  memories,
		"mastery":   mastery,
		"due_count": dueCount,
	})
}

func (s *Server) handleAddCourseMemory(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var body struct {
		Category string `json:"category"`
		Content  string `json:"content"`
		Global   bool   `json:"global"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "记忆参数格式无效。")
		return
	}
	cid := r.PathValue("courseId")
	if body.Global {
		cid = ""
	}
	item, err := s.deps.Memory.Remember(r.Context(), cid, body.Category, body.Content)
	if err != nil {
		if errors.Is(err, memory.ErrInvalidInput) {
			writeError(w, http.StatusBadRequest, "invalid_input", "记忆内容不能为空。")
			return
		}
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (s *Server) handleDeleteMemory(w http.ResponseWriter, r *http.Request) {
	err := s.deps.Memory.Delete(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, memory.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "未找到该记忆条目。")
			return
		}
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleListTutorSessions(w http.ResponseWriter, r *http.Request) {
	items, err := s.deps.Tutor.ListSessions(r.Context(), r.PathValue("courseId"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": items})
}

func (s *Server) handleCreateTutorSession(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var body struct {
		LectureID string `json:"lecture_id"`
		Topic     string `json:"topic"`
		Mode      string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "创建辅导会话参数无效。")
		return
	}
	sess, err := s.deps.Tutor.CreateSession(r.Context(), r.PathValue("courseId"), body.LectureID, body.Topic, body.Mode)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, sess)
}

func (s *Server) handleGetTutorSession(w http.ResponseWriter, r *http.Request) {
	detail, err := s.deps.Tutor.GetSessionDetail(r.Context(), r.PathValue("sessionId"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleSendTutorTurn(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	var body agent.TutorTurnRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "消息参数格式无效。")
		return
	}
	body.SessionID = r.PathValue("sessionId")
	body.DeepSeekKey, _ = s.deps.Vault.Get(secrets.ProviderDeepSeek)
	body.EmbeddingKey, body.EmbeddingBaseURL, body.EmbeddingModel, _ = s.deps.Vault.ResolveEmbeddingConfig()
	resp, err := s.deps.Tutor.SendTurn(r.Context(), body)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCompleteTutorSession(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var body struct {
		Outcome string `json:"outcome"`
		Note    string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "结算参数无效。")
		return
	}
	res, err := s.deps.Tutor.CompleteSession(r.Context(), r.PathValue("sessionId"), body.Outcome, body.Note)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
