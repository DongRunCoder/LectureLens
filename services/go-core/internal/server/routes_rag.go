package server

import (
	"encoding/json"
	"net/http"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func (s *Server) registerRAGRoutes() {
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/rag/index", s.requireAuth(s.handleRAGIndex))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/rag/search", s.requireAuth(s.handleRAGSearch))
	s.mux.HandleFunc("GET /api/v1/courses/{courseId}/graph", s.requireAuth(s.handleGetCourseGraph))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/graph/build", s.requireAuth(s.handleBuildCourseGraph))
	s.mux.HandleFunc("GET /api/v1/courses/{courseId}/graph/prerequisites", s.requireAuth(s.handleTracePrerequisites))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/agent/ask", s.requireAuth(s.handleAgentAsk))
}

func (s *Server) handleRAGIndex(w http.ResponseWriter, r *http.Request) {
	courseID := r.PathValue("courseId")
	apiKey, baseURL, model, _ := s.deps.Vault.ResolveEmbeddingConfig()
	rep, err := s.deps.RAG.IndexCourse(r.Context(), courseID, apiKey, baseURL, model)
	if err != nil {
		writeRepoError(w, err)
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
	embKey, embBase, embModel, _ := s.deps.Vault.ResolveEmbeddingConfig()
	dsKey, _ := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	res, err := s.deps.RAG.HybridSearch(r.Context(), r.PathValue("courseId"), body.Query, body.Limit, rag.SearchOptions{
		EmbeddingKey:     embKey,
		EmbeddingBaseURL: embBase,
		EmbeddingModel:   embModel,
		DeepSeekKey:      dsKey,
	})
	if err != nil {
		writeRepoError(w, err)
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
	dsKey, _ := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	g, err := s.deps.RAG.BuildCourseConceptGraph(r.Context(), r.PathValue("courseId"), dsKey)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, g)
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
	dsKey, _ := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	embKey, embBase, embModel, _ := s.deps.Vault.ResolveEmbeddingConfig()
	resp, err := s.deps.RAGAgent.Ask(r.Context(), agent.AskRequest{
		CourseID:         r.PathValue("courseId"),
		Question:         body.Question,
		DeepSeekKey:      dsKey,
		EmbeddingKey:     embKey,
		EmbeddingBaseURL: embBase,
		EmbeddingModel:   embModel,
	})
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}
