package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
)

func (s *Server) registerCourseRoutes() {
	s.mux.HandleFunc("GET /api/v1/courses", s.requireAuth(s.handleListCourses))
	s.mux.HandleFunc("POST /api/v1/courses", s.requireAuth(s.handleCreateCourse))
	s.mux.HandleFunc("PATCH /api/v1/courses/{id}/skill", s.requireAuth(s.handlePatchCourseSkill))
	s.mux.HandleFunc("DELETE /api/v1/courses/{id}", s.requireAuth(s.handleDeleteCourse))

	s.mux.HandleFunc("GET /api/v1/courses/{courseId}/lectures", s.requireAuth(s.handleListLectures))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/lectures", s.requireAuth(s.handleCreateLecture))
	s.mux.HandleFunc("DELETE /api/v1/lectures/{id}", s.requireAuth(s.handleDeleteLecture))

	s.mux.HandleFunc("GET /api/v1/lectures/{lectureId}/bookmarks", s.requireAuth(s.handleListBookmarks))
	s.mux.HandleFunc("POST /api/v1/lectures/{lectureId}/bookmarks", s.requireAuth(s.handleCreateBookmark))
	s.mux.HandleFunc("PATCH /api/v1/bookmarks/{id}", s.requireAuth(s.handlePatchBookmark))
	s.mux.HandleFunc("DELETE /api/v1/bookmarks/{id}", s.requireAuth(s.handleDeleteBookmark))

	s.mux.HandleFunc("GET /api/v1/jobs/incomplete", s.requireAuth(s.handleListIncompleteJobs))
	s.mux.HandleFunc("GET /api/v1/jobs/{id}", s.requireAuth(s.handleJob))
	s.mux.HandleFunc("POST /api/v1/jobs/{id}/{action}", s.requireAuth(s.handleJob))
}

func writeRepoError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, repo.ErrJobConflict):
		writeError(w, http.StatusConflict, "job_conflict", "任务状态已改变，请刷新后重试。")
	case errors.Is(err, repo.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid_input", "输入参数不合法或超过长度限制。")
	case errors.Is(err, repo.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "目标记录不存在。")
	case errors.Is(err, repo.ErrRecordingActive):
		writeError(w, http.StatusConflict, "recording_active", "请保存并结束正在进行的录音后再删除。")
	default:
		writeError(w, http.StatusInternalServerError, "storage_error", "本地数据库操作失败，请重试。")
	}
}

func (s *Server) handleListCourses(w http.ResponseWriter, r *http.Request) {
	items, err := s.deps.Repo.ListCourses(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"courses": items})
}

func (s *Server) handleCreateCourse(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	var body struct {
		Code    string `json:"code"`
		Title   string `json:"title"`
		Term    string `json:"term"`
		SkillID string `json:"skill_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "请求体格式无效。")
		return
	}
	var item repo.Course
	err := s.withCourseSkill(body.SkillID, func(skillID string) error {
		var err error
		item, err = s.deps.Repo.CreateCourseWithSkill(r.Context(), body.Code, body.Title, body.Term, skillID)
		return err
	})
	if err != nil {
		writeCourseSkillError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (s *Server) handlePatchCourseSkill(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4*1024)
	var body struct {
		SkillID string `json:"skill_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "请求体格式无效。")
		return
	}
	var item repo.Course
	err := s.withCourseSkill(body.SkillID, func(skillID string) error {
		var err error
		item, err = s.deps.Repo.UpdateCourseSkill(r.Context(), r.PathValue("id"), skillID)
		return err
	})
	if err != nil {
		writeCourseSkillError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) withCourseSkill(id string, save func(string) error) error {
	if s.deps.Skills == nil {
		return save(id)
	}
	return s.deps.Skills.WithResolvedSkill(id, func(skill skills.Skill, found bool) error {
		if !found {
			return skills.ErrSkillNotFound
		}
		return save(skill.ID)
	})
}

func writeCourseSkillError(w http.ResponseWriter, err error) {
	if errors.Is(err, skills.ErrSkillNotFound) {
		writeError(w, http.StatusBadRequest, "invalid_skill", "指定的学科 Skill 不存在。")
		return
	}
	writeRepoError(w, err)
}
func (s *Server) handleDeleteCourse(w http.ResponseWriter, r *http.Request) {
	s.deleteWithRecordingGuard(w, r, true)
}

func (s *Server) handleListLectures(w http.ResponseWriter, r *http.Request) {
	items, err := s.deps.Repo.ListLectures(r.Context(), r.PathValue("courseId"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"lectures": items})
}

func (s *Server) handleCreateLecture(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	var body struct {
		Title      string `json:"title"`
		SourceType string `json:"source_type"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "请求体格式无效。")
		return
	}
	item, err := s.deps.Repo.CreateLecture(r.Context(), r.PathValue("courseId"), body.Title, body.SourceType)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (s *Server) handleDeleteLecture(w http.ResponseWriter, r *http.Request) {
	s.deleteWithRecordingGuard(w, r, false)
}

func (s *Server) handleListBookmarks(w http.ResponseWriter, r *http.Request) {
	items, err := s.deps.Repo.ListBookmarks(r.Context(), r.PathValue("lectureId"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bookmarks": items})
}

func (s *Server) handleCreateBookmark(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	var body struct {
		Tag         string `json:"tag"`
		TimestampMS int64  `json:"timestamp_ms"`
		Note        string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "请求体格式无效。")
		return
	}
	item, err := s.deps.Repo.CreateBookmark(r.Context(), r.PathValue("lectureId"), body.Tag, body.TimestampMS, body.Note)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if s.deps.Hub != nil {
		s.deps.Hub.Publish("bookmark", item)
	}
	writeJSON(w, http.StatusCreated, item)
}

func (s *Server) handlePatchBookmark(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4*1024)
	var body struct {
		Resolved bool `json:"resolved"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "请求体格式无效。")
		return
	}
	if err := s.deps.Repo.SetBookmarkResolved(r.Context(), r.PathValue("id"), body.Resolved); err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"updated": true})
}

func (s *Server) handleDeleteBookmark(w http.ResponseWriter, r *http.Request) {
	if err := s.deps.Repo.DeleteBookmark(r.Context(), r.PathValue("id")); err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleListIncompleteJobs(w http.ResponseWriter, r *http.Request) {
	items, err := s.deps.Repo.ListIncompleteJobs(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": items})
}

func (s *Server) handleJob(w http.ResponseWriter, r *http.Request) {
	var job repo.Job
	var err error
	if r.Method == http.MethodGet {
		job, err = s.deps.Repo.GetJob(r.Context(), r.PathValue("id"))
	} else {
		job, err = s.deps.Repo.ControlJob(r.Context(), r.PathValue("id"), r.PathValue("action"))
		if err == nil && job.State == "queued" && job.JobType == repo.DocumentProcessingJob {
			s.WakeDocumentProcessing()
		}
	}
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if r.Method == http.MethodPost {
		if job.State == "paused" || job.State == "cancelled" {
			if fn, ok := s.batchCancels.Load(batchKey{job.ID, job.Generation - 1}); ok {
				fn.(context.CancelFunc)()
			}
		}
		s.wakeBatch(job)
		s.publishJob(job)
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": job})
}
