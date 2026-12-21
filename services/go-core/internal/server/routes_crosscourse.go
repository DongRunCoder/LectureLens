package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/dongruncoder/lecture-lens/go-core/internal/crosscourse"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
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
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&body); err != io.EOF &&
		(err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_payload", "跨课程分析参数格式无效。")
		return
	}
	dsKey, _ := s.resolveChatKey()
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
		var target *crosscourse.ClusterMember
		for i := range cl.Members {
			member := &cl.Members[i]
			if body.PrimaryCourseID != "" {
				if member.CourseID == body.PrimaryCourseID {
					target = member
					break
				}
			} else if target == nil || member.MasteryScore < target.MasteryScore {
				target = member
			}
		}
		if target == nil {
			writeRepoError(w, repo.ErrNotFound)
			return
		}
		sess, err := s.deps.Tutor.CreateSession(r.Context(), target.CourseID, "", target.LocalName, "socratic")
		if err != nil {
			writeRepoError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"session": sess, "cluster": cl})
		return
	}

	if body.Action != "soft_sync" {
		writeError(w, http.StatusBadRequest, "invalid_action", "未知的跨课联学操作。")
		return
	}
	if body.Outcome != "" && body.Outcome != "mastered" {
		writeError(w, http.StatusBadRequest, "invalid_transfer_outcome", "迁移提示只能使用已掌握的来源考点。")
		return
	}
	if body.PrimaryCourseID == "" {
		writeError(w, http.StatusBadRequest, "transfer_source_required", "请选择迁移提示的来源课程。")
		return
	}
	res, err := s.deps.CrossCourse.SaveTransferHints(r.Context(), clusterID, body.PrimaryCourseID)
	if errors.Is(err, crosscourse.ErrTransferSourceNotReady) {
		writeError(w, http.StatusConflict, "transfer_source_not_ready", "请先在来源课程确认已掌握的考点，并完成到期复习。")
		return
	}
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
