package server

import (
	"encoding/json"
	"net/http"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func (s *Server) registerVerifierRoutes() {
	s.mux.HandleFunc("POST /api/v1/agent/sandbox/exec", s.requireAuth(s.handleSandboxExec))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/agent/verify-question", s.requireAuth(s.handleVerifyQuestion))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/agent/verify-answer", s.requireAuth(s.handleVerifyStudentAnswer))
	s.mux.HandleFunc("POST /api/v1/lectures/{lectureId}/segments/{segmentId}/critic", s.requireAuth(s.handleDiffGuardCritic))
}

func (s *Server) handleSandboxExec(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	var body struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "代码参数格式无效。")
		return
	}
	if s.deps.Sandbox == nil {
		writeJSON(w, http.StatusOK, agent.SandboxResult{
			Passed:    false,
			ErrorCode: "worker_unavailable",
			Stderr:    "Python Worker 未启动，无法运行 CodeAct 计算沙盒。",
		})
		return
	}
	res, _ := s.deps.Sandbox.ExecutePython(r.Context(), body.Code)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleVerifyQuestion(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 32*1024)
	var body agent.QuestionVerifyRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "验算参数格式无效。")
		return
	}
	body.CourseID = r.PathValue("courseId")
	body.DeepSeekKey, _ = s.deps.Vault.Get(secrets.ProviderDeepSeek)
	rep, err := s.deps.Verifier.VerifyQuestionWithCodeAct(r.Context(), body)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleVerifyStudentAnswer(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	var body agent.StudentVerifyRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "核对参数格式无效。")
		return
	}
	body.CourseID = r.PathValue("courseId")
	body.DeepSeekKey, _ = s.deps.Vault.Get(secrets.ProviderDeepSeek)
	res, err := s.deps.Verifier.VerifyStudentQuantitativeAnswer(r.Context(), body)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDiffGuardCritic(w http.ResponseWriter, r *http.Request) {
	lectureID := r.PathValue("lectureId")
	segmentID := r.PathValue("segmentId")
	lec, err := s.deps.Repo.GetLecture(r.Context(), lectureID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	dsKey, _ := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	rep, err := s.deps.Verifier.CritiqueDiffGuardRepair(r.Context(), lec.CourseID, lectureID, segmentID, dsKey)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}
