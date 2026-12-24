package server

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func (s *Server) registerRAGRoutes() {
	s.mux.HandleFunc("GET /api/v1/courses/{courseId}/rag/index", s.requireAuth(s.handleRAGIndexCoverage))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/rag/index", s.requireAuth(s.handleRAGIndex))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/rag/search", s.requireAuth(s.handleRAGSearch))
	s.mux.HandleFunc("GET /api/v1/courses/{courseId}/graph", s.requireAuth(s.handleGetCourseGraph))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/graph/build", s.requireAuth(s.handleBuildCourseGraph))
	s.mux.HandleFunc("GET /api/v1/courses/{courseId}/graph/prerequisites", s.requireAuth(s.handleTracePrerequisites))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/agent/ask", s.requireAuth(s.handleAgentAsk))
}

func (s *Server) handleRAGIndexCoverage(w http.ResponseWriter, r *http.Request) {
	key, base, model, _ := s.deps.Vault.ResolveEmbeddingConfig()
	coverage, err := s.deps.RAG.CourseIndexCoverage(r.Context(), r.PathValue("courseId"), key, base, model)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, coverage)
}

func (s *Server) handleRAGIndex(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RequestID string `json:"request_id"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&body); err != nil {
			writeRepoError(w, repo.ErrInvalidInput)
			return
		}
	}
	rep, err, accepted := s.startBatch(w, r, repo.IndexJob, indexOptions{RequestID: body.RequestID})
	if accepted {
		return
	}
	if writeSpendPause(w, err) {
		return
	}
	if err != nil {
		writeCourseResultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleRAGSearch(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	var body struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "检索参数格式无效。")
		return
	}
	courseID := r.PathValue("courseId")
	dsKey, embedding, credential := s.deps.Vault.CaptureRetrievalCredentials()
	guard := s.deps.Repo.NewResultGuard(credential)
	guard.RequireCourse(courseID)
	res, err := s.deps.RAG.HybridSearch(r.Context(), courseID, body.Query, body.Limit, rag.SearchOptions{
		EmbeddingKey:     embedding.APIKey,
		EmbeddingBaseURL: embedding.BaseURL,
		EmbeddingModel:   embedding.Model,
		DeepSeekKey:      dsKey,
		CheckCredential:  func() error { return guard.CheckCredential(r.Context()) },
	})
	if err != nil {
		writeRepoError(w, err)
		return
	}
	hits := make([]repo.KnowledgeHit, 0, len(res.Hits))
	for _, hit := range res.Hits {
		hits = append(hits, hit.KnowledgeHit)
	}
	guard.RequireEvidence(courseID, hits)
	if err := guard.Check(r.Context()); err != nil {
		writeCourseResultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetCourseGraph(w http.ResponseWriter, r *http.Request) {
	g, err := s.deps.RAG.GetCourseGraph(r.Context(), r.PathValue("courseId"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

func (s *Server) handleBuildCourseGraph(w http.ResponseWriter, r *http.Request) {
	dsKey, guard := s.deps.Vault.CaptureChatCredential()
	g, err := s.deps.RAG.BuildCourseConceptGraphGuarded(r.Context(), r.PathValue("courseId"), dsKey, guard)
	switch {
	case errors.Is(err, rag.ErrGraphProvider):
		writeError(w, http.StatusBadGateway, "graph_upstream_invalid", "云端未返回可用的概念图，已保留上一次的图谱。")
	case errors.Is(err, rag.ErrGraphSourcesChanged):
		writeError(w, http.StatusConflict, "graph_sources_changed", "构建期间课程资料或图谱已更新，本次结果已丢弃，请重新构建。")
	case errors.Is(err, secrets.ErrChatCredentialsChanged):
		writeError(w, http.StatusConflict, "graph_credentials_changed", "构建期间对话模型密钥已撤销或更新，本次结果未保存，请重新构建。")
	case err != nil:
		writeRepoError(w, err)
	default:
		writeJSON(w, http.StatusOK, g)
	}
}

func (s *Server) handleTracePrerequisites(w http.ResponseWriter, r *http.Request) {
	topic := r.URL.Query().Get("topic")
	chain, err := s.deps.RAG.TracePrerequisites(r.Context(), r.PathValue("courseId"), topic, 3)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, chain)
}

func (s *Server) handleAgentAsk(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	var body struct {
		Question string `json:"question"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "提问参数格式无效。")
		return
	}
	dsKey, embedding, credential := s.deps.Vault.CaptureRetrievalCredentials()
	guard := s.deps.Repo.NewResultGuard(credential)
	resp, err := s.deps.RAGAgent.Ask(r.Context(), agent.AskRequest{
		CourseID:         r.PathValue("courseId"),
		Question:         body.Question,
		DeepSeekKey:      dsKey,
		EmbeddingKey:     embedding.APIKey,
		EmbeddingBaseURL: embedding.BaseURL,
		EmbeddingModel:   embedding.Model,
		ResultGuard:      guard,
	})
	if err == nil {
		err = guard.Check(r.Context())
	}
	if err != nil {
		writeCourseResultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func writeCourseResultError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, secrets.ErrChatCredentialsChanged), errors.Is(err, secrets.ErrEmbeddingCredentialsChanged):
		writeError(w, http.StatusConflict, "course_result_credentials_changed", "处理期间云端配置已更改，本次结果已丢弃，请重试。")
	case errors.Is(err, repo.ErrResultInputsChanged):
		writeError(w, http.StatusConflict, "course_result_sources_changed", "处理期间课程资料已更改，本次结果已丢弃，请重试。")
	default:
		writeRepoError(w, err)
	}
}
