package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

var errSkillInUse = errors.New("skill has active references")

func (s *Server) registerSkillAndTraceRoutes() {
	s.mux.HandleFunc("GET /api/v1/skills", s.requireAuth(s.handleListSkills))
	s.mux.HandleFunc("GET /api/v1/skills/{id}", s.requireAuth(s.handleGetSkill))
	s.mux.HandleFunc("POST /api/v1/skills", s.requireAuth(s.handleSaveCustomSkill))
	s.mux.HandleFunc("DELETE /api/v1/skills/{id}", s.requireAuth(s.handleDeleteCustomSkill))

	s.mux.HandleFunc("GET /api/v1/agent/traces", s.requireAuth(s.handleListTraces))
	s.mux.HandleFunc("GET /api/v1/agent/traces/{runId}", s.requireAuth(s.handleGetTraceDetail))
}

func (s *Server) handleListSkills(w http.ResponseWriter, _ *http.Request) {
	if s.deps.Skills == nil {
		writeJSON(w, http.StatusOK, map[string]any{"skills": []skills.Skill{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"skills": s.deps.Skills.List()})
}

func (s *Server) handleGetSkill(w http.ResponseWriter, r *http.Request) {
	if s.deps.Skills == nil {
		writeError(w, http.StatusNotFound, "skill_not_found", "Skill 注册表未初始化。")
		return
	}
	sk, ok := s.deps.Skills.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "skill_not_found", "未找到指定学科 Skill。")
		return
	}
	writeJSON(w, http.StatusOK, sk)
}

func (s *Server) handleSaveCustomSkill(w http.ResponseWriter, r *http.Request) {
	if s.deps.Skills == nil {
		writeError(w, http.StatusServiceUnavailable, "skills_unavailable", "Skill 注册表不可用。")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32*1024)
	var body skills.Skill
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "Skill 请求体格式无效。")
		return
	}
	saved, err := s.deps.Skills.SaveCustom(body)
	if err != nil {
		switch {
		case errors.Is(err, skills.ErrInvalidSkill):
			writeError(w, http.StatusBadRequest, "invalid_skill", err.Error())
		case errors.Is(err, skills.ErrBuiltinProtect):
			writeError(w, http.StatusBadRequest, "builtin_protected", "该 ID 已由内置学科 Skill 使用，请输入新的 ID。")
		case errors.Is(err, skills.ErrSkillFileConflict):
			writeError(w, http.StatusConflict, "skill_file_conflict", "多个本地文件使用同一个 Skill ID，请先处理重复文件。")
		default:
			writeError(w, http.StatusInternalServerError, "skill_save_failed", "保存自定义 Skill 失败。")
		}
		return
	}
	writeJSON(w, http.StatusCreated, saved)
}

func (s *Server) handleDeleteCustomSkill(w http.ResponseWriter, r *http.Request) {
	if s.deps.Skills == nil {
		writeError(w, http.StatusServiceUnavailable, "skills_unavailable", "Skill 注册表不可用。")
		return
	}
	err := s.deps.Skills.DeleteCustomIf(r.PathValue("id"), func(id string) error {
		return s.checkSkillUnused(r.Context(), id)
	})
	if err != nil {
		switch {
		case errors.Is(err, skills.ErrBuiltinProtect):
			writeError(w, http.StatusBadRequest, "builtin_protected", "内置学科 Skill 不可删除。")
		case errors.Is(err, skills.ErrSkillNotFound):
			writeError(w, http.StatusNotFound, "skill_not_found", "未找到该自定义 Skill。")
		case errors.Is(err, skills.ErrInvalidSkill):
			writeError(w, http.StatusBadRequest, "invalid_skill", "非法的 Skill ID。")
		case errors.Is(err, skills.ErrSkillFileConflict):
			writeError(w, http.StatusConflict, "skill_file_conflict", "多个本地文件使用同一个 Skill ID，请先处理重复文件。")
		case errors.Is(err, errSkillInUse):
			writeError(w, http.StatusConflict, "skill_in_use", "课程或旧版辅导会话仍在使用此 Skill。请更换课程绑定，或继续一次旧会话以固定其版本。")
		default:
			writeError(w, http.StatusInternalServerError, "skill_delete_failed", "删除自定义 Skill 失败。")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) checkSkillUnused(ctx context.Context, id string) error {
	if s.deps.Store == nil {
		return nil
	}
	var used bool
	err := s.deps.Store.DB().QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM courses WHERE skill_id = ?
			UNION ALL
			SELECT 1 FROM tutor_sessions WHERE skill_id = ? AND status = 'active' AND skill_snapshot_json = ''
		)`, id, id).Scan(&used)
	if err != nil {
		return err
	}
	if used {
		return errSkillInUse
	}
	return nil
}
func (s *Server) handleListTraces(w http.ResponseWriter, r *http.Request) {
	if s.deps.Tracer == nil {
		writeJSON(w, http.StatusOK, map[string]any{"runs": []trace.Run{}})
		return
	}
	limit := 30
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	runs, err := s.deps.Tracer.ListRuns(r.Context(), r.URL.Query().Get("course_id"), r.URL.Query().Get("agent_type"), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "trace_query_failed", "读取 Agent 轨迹列表失败。")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (s *Server) handleGetTraceDetail(w http.ResponseWriter, r *http.Request) {
	if s.deps.Tracer == nil {
		writeError(w, http.StatusNotFound, "trace_not_found", "轨迹记录器未启用。")
		return
	}
	detail, err := s.deps.Tracer.GetRunDetail(r.Context(), r.PathValue("runId"))
	if err != nil {
		if errors.Is(err, trace.ErrRunNotFound) {
			writeError(w, http.StatusNotFound, "trace_not_found", "未找到该 Agent 运行轨迹。")
			return
		}
		writeError(w, http.StatusInternalServerError, "trace_query_failed", "读取 Agent 轨迹详情失败。")
		return
	}
	writeJSON(w, http.StatusOK, detail)
}
