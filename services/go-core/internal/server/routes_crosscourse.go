package server

import (
	"encoding/json"
	"net/http"

	"github.com/dongruncoder/lecture-lens/go-core/internal/crosscourse"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func (s *Server) registerCrossCourseRoutes() {
	s.mux.HandleFunc("POST /api/v1/cross-course/analyze", s.requireAuth(s.handleCrossCourseAnalyze))
	s.mux.HandleFunc("GET /api/v1/cross-course/clusters", s.requireAuth(s.handleCrossCourseList))
	s.mux.HandleFunc("POST /api/v1/cross-course/clusters/{id}/study-bridge", s.requireAuth(s.handleCrossCourseStudyBridge))
}

func (s *Server) handleCrossCourseAnalyze(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	var body struct {
		CourseIDs []string `json:"course_ids"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	dsKey, _ := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	embKey, embBase, embModel, _ := s.deps.Vault.ResolveEmbeddingConfig()

	rep, err := s.deps.CrossCourse.Analyze(r.Context(), crosscourse.AnalyzeOptions{
		CourseIDs:        body.CourseIDs,
		DeepSeekKey:      dsKey,
		EmbeddingKey:     embKey,
		EmbeddingBaseURL: embBase,
		EmbeddingModel:   embModel,
	})
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleCrossCourseList(w http.ResponseWriter, r *http.Request) {
	clusters, err := s.deps.CrossCourse.ListClusters(r.Context(), 30)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	shortcuts := make([]crosscourse.SharedCluster, 0)
	for _, cl := range clusters {
		if cl.TransferReady {
			shortcuts = append(shortcuts, cl)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"clusters":           clusters,
		"transfer_shortcuts": shortcuts,
	})
}

func (s *Server) handleCrossCourseStudyBridge(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var body struct {
		Action          string `json:"action"` // soft_sync | start_tutor
		PrimaryCourseID string `json:"primary_course_id"`
		Outcome         string `json:"outcome"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "跨课联学参数格式无效。")
		return
	}
	clusterID := r.PathValue("id")
	if body.Action == "start_tutor" {
		cl, err := s.deps.CrossCourse.GetCluster(r.Context(), clusterID)
		if err != nil {
			writeRepoError(w, err)
			return
		}
		targetCourse := body.PrimaryCourseID
		if targetCourse == "" && len(cl.Members) > 0 {
			// Pick the weakest member course by default for highest study ROI!
			targetCourse = cl.Members[0].CourseID
			minScore := cl.Members[0].MasteryScore
			for _, m := range cl.Members[1:] {
				if m.MasteryScore < minScore {
					minScore = m.MasteryScore
					targetCourse = m.CourseID
				}
			}
		}
		sess, err := s.deps.Tutor.CreateSession(r.Context(), targetCourse, "", cl.CanonicalName, "socratic")
		if err != nil {
			writeRepoError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"session": sess, "cluster": cl})
		return
	}

	outcome := body.Outcome
	if outcome == "" {
		outcome = "mastered"
	}
	res, err := s.deps.CrossCourse.ApplyCrossCourseOutcome(r.Context(), clusterID, body.PrimaryCourseID, outcome)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
