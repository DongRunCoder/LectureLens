package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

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
	courseID := strings.TrimSpace(r.PathValue("courseId"))
	if courseID == "" {
		writeMemoryError(w, memory.ErrCourseNotFound)
		return
	}
	var offset int
	if requested := r.URL.Query().Get("offset"); requested != "" {
		parsed, err := strconv.ParseUint(requested, 10, 31)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_memory_offset", "记忆分页位置无效。")
			return
		}
		offset = int(parsed)
	}
	memories, nextOffset, err := s.deps.Memory.RecallPage(r.Context(), courseID, 20, offset)
	if err != nil {
		writeMemoryError(w, err)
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
		"memories":    memories,
		"mastery":     mastery,
		"due_count":   dueCount,
		"next_offset": nextOffset,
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
	courseID := strings.TrimSpace(r.PathValue("courseId"))
	if courseID == "" {
		writeMemoryError(w, memory.ErrCourseNotFound)
		return
	}
	item, err := s.deps.Memory.RememberFromCourse(r.Context(), courseID, body.Global, body.Category, body.Content)
	if err != nil {
		writeMemoryError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func writeMemoryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, memory.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid_input", "记忆的输入无效。")
	case errors.Is(err, memory.ErrCourseNotFound):
		writeError(w, http.StatusNotFound, "not_found", "目标课程不存在。")
	default:
		writeRepoError(w, err)
	}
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
	chatKey, embedding, credentialGuard := s.deps.Vault.CaptureRetrievalCredentials()
	body.DeepSeekKey, body.ChatCredentialGuard = chatKey, credentialGuard
	body.EmbeddingKey, body.EmbeddingBaseURL, body.EmbeddingModel = embedding.APIKey, embedding.BaseURL, embedding.Model
	resp, err := s.deps.Tutor.SendTurn(r.Context(), body)
	if err != nil {
		writeTutorSessionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCompleteTutorSession(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var body struct {
		CourseID string `json:"course_id"`
		Outcome  string `json:"outcome"`
		Note     string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "结算参数无效。")
		return
	}
	res, err := s.deps.Tutor.CompleteSession(r.Context(), r.PathValue("sessionId"), body.CourseID, body.Outcome, body.Note)
	if err != nil {
		writeTutorSessionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func writeTutorSessionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, agent.ErrTutorSessionResolved):
		writeError(w, http.StatusConflict, "tutor_session_resolved", "该辅导会话已结算。")
	case errors.Is(err, agent.ErrTutorSessionEmpty):
		writeError(w, http.StatusConflict, "tutor_session_empty", "请先完成一轮辅导对话，再记录学习自评。")
	case errors.Is(err, agent.ErrTutorTurnStale):
		writeError(w, http.StatusConflict, "tutor_turn_stale", "辅导会话已更新，请查看最新消息后重试。")
	case errors.Is(err, agent.ErrTutorSourcesChanged):
		writeError(w, http.StatusConflict, "tutor_sources_changed", "本轮使用的资料或记忆已变更，请重新发送。")
	case errors.Is(err, secrets.ErrChatCredentialsChanged):
		writeError(w, http.StatusConflict, "tutor_chat_credentials_changed", "云端密钥已更改，本轮辅导没有保存。请重新发送。")
	case errors.Is(err, secrets.ErrEmbeddingCredentialsChanged):
		writeError(w, http.StatusConflict, "tutor_embedding_credentials_changed", "向量检索配置已更改，本轮辅导没有保存。请重新发送。")
	default:
		writeRepoError(w, err)
	}
}
