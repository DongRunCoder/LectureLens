package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/exam"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func (s *Server) registerExamRoutes() {
	s.mux.HandleFunc("GET /api/v1/courses/{courseId}/exam/dashboard", s.requireAuth(s.handleExamDashboard))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/exam/extract/{docId}", s.requireAuth(s.handleExtractExamDoc))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/exam/analyze", s.requireAuth(s.handleAnalyzeExam))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/exam/mock", s.requireAuth(s.handleGenerateMockExam))
	s.mux.HandleFunc("POST /api/v1/mock-exams/{id}/submit", s.requireAuth(s.handleSubmitMockAttempt))
	s.mux.HandleFunc("POST /api/v1/mock-exams/{id}/variant", s.requireAuth(s.handleGenerateVariant))
	s.mux.HandleFunc("PATCH /api/v1/courses/{courseId}/mastery", s.requireAuth(s.handlePatchMastery))
}

func (s *Server) examEngine() *exam.Engine {
	return exam.NewEngine(s.deps.Repo, s.deps.DeepSeek)
}

func (s *Server) handleExamDashboard(w http.ResponseWriter, r *http.Request) {
	courseID := r.PathValue("courseId")
	docs, err := s.deps.Repo.ListDocuments(r.Context(), courseID, "", "")
	if err != nil {
		writeRepoError(w, err)
		return
	}
	examDocs := make([]repo.Document, 0)
	for _, d := range docs {
		if d.DocType == "homework" || d.DocType == "past_exam" || d.DocType == "study_guide" {
			examDocs = append(examDocs, d)
		}
	}
	items, _ := s.deps.Repo.ListCourseExamItems(r.Context(), courseID)
	report, err := s.examEngine().ComputeHeatmap(r.Context(), courseID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	// Restore saved AI professor profile if one was previously generated.
	if latest, found, err := s.deps.Repo.GetLatestExamAnalysis(r.Context(), courseID); err == nil && found && latest.ProfessorProfileJSON != "" {
		var savedProf exam.ProfessorProfile
		if json.Unmarshal([]byte(latest.ProfessorProfileJSON), &savedProf) == nil && savedProf.StyleSummaryZh != "" {
			savedProf.TypeBreakdown = report.ProfessorProfile.TypeBreakdown
			savedProf.TopFocusTopics = report.ProfessorProfile.TopFocusTopics
			report.ProfessorProfile = savedProf
		}
	}

	rawMocks, _ := s.deps.Repo.ListMockExams(r.Context(), courseID)
	mocks := make([]exam.MockExamView, 0, len(rawMocks))
	for _, m := range rawMocks {
		attempts, _ := s.deps.Repo.ListPracticeAttempts(r.Context(), m.ID)
		view := exam.DecodeMockExamView(m, attempts)
		variants, err := s.examEngine().ListMockVariants(r.Context(), m.ID)
		if err != nil {
			writeRepoError(w, err)
			return
		}
		view.Variants = variants
		mocks = append(mocks, view)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"documents":  examDocs,
		"exam_items": items,
		"heatmap":    report,
		"mock_exams": mocks,
	})
}

func (s *Server) handleExtractExamDoc(w http.ResponseWriter, r *http.Request) {
	courseID := r.PathValue("courseId")
	doc, err := s.deps.Repo.GetDocument(r.Context(), r.PathValue("docId"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if doc.CourseID != courseID {
		writeRepoError(w, repo.ErrNotFound)
		return
	}
	pages, err := s.deps.Repo.ListDocumentPages(r.Context(), doc.ID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	dsKey, _ := s.resolveChatKey()
	items, err := s.examEngine().ExtractDocumentItems(r.Context(), courseID, doc, pages, dsKey)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	report, _ := s.examEngine().ComputeHeatmap(r.Context(), courseID)
	current, _ := s.deps.Repo.GetDocument(r.Context(), doc.ID)
	data := map[string]any{"extracted_count": len(items), "items": items, "heatmap": report, "extraction_source": current.ExtractionSource, "degraded": current.ExtractionSource == "local_fallback"}
	if current.ExtractionSource == "local_fallback" {
		data["degraded_reason"] = "model_unavailable"
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *Server) handleAnalyzeExam(w http.ResponseWriter, r *http.Request) {
	courseID := r.PathValue("courseId")
	dsKey, _ := s.resolveChatKey()
	report, err := s.examEngine().AnalyzeAndSave(r.Context(), courseID, dsKey)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) handleGenerateMockExam(w http.ResponseWriter, r *http.Request) {
	courseID := r.PathValue("courseId")
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var body struct {
		Title         string                 `json:"title"`
		Mode          string                 `json:"mode"` // weakness_sprint | full_mock
		QuestionCount int                    `json:"question_count"`
		Format        exam.MockFormatOptions `json:"format"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	dsKey, _ := s.resolveChatKey()
	view, err := s.examEngine().GenerateAdaptiveMockExamWithOptions(
		r.Context(), courseID, body.Title, body.Mode, body.QuestionCount, body.Format, dsKey,
	)
	if err != nil {
		if writeSpendPause(w, err) {
			return
		}
		if errors.Is(err, exam.ErrNoReviewTopics) {
			writeError(w, http.StatusConflict, "no_review_topics", "当前考点均已掌握且尚未到期。到期后会自动重新加入复习和出题。")
			return
		}
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

func (s *Server) handleSubmitMockAttempt(w http.ResponseWriter, r *http.Request) {
	mockID := r.PathValue("id")
	r.Body = http.MaxBytesReader(w, r.Body, 32*1024)
	var body struct {
		CourseID     string `json:"course_id"`
		QuestionID   string `json:"question_id"`
		GradingMode  string `json:"grading_mode"` // self | ai
		Outcome      string `json:"outcome"`      // mastered | partial | wrong
		UserAnswer   string `json:"user_answer"`
		ErrorPattern string `json:"error_pattern"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.QuestionID) == "" {
		writeError(w, http.StatusBadRequest, "invalid_payload", "请提供有效的题目 ID 与作答反馈。")
		return
	}
	if err := s.checkMockExamCourse(r, mockID, body.CourseID); err != nil {
		writeRepoError(w, err)
		return
	}
	attempt, evolved, err := s.examEngine().WithGradingSandbox(s.deps.Sandbox).SubmitAndEvolve(
		r.Context(), mockID, body.QuestionID, body.GradingMode, body.Outcome, body.UserAnswer, body.ErrorPattern, s.deps.Vault,
	)
	if err != nil {
		switch {
		case errors.Is(err, exam.ErrAIGradingRequiresAnswer):
			writeError(w, http.StatusBadRequest, "ai_grade_answer_required", "请先填写答案，再提交 AI 批改。")
		case errors.Is(err, exam.ErrAIGradingUnconfigured):
			writeError(w, http.StatusBadRequest, "ai_grade_unconfigured", "请配置对话模型 API Key 后重试，或使用一键自评。")
		case errors.Is(err, secrets.ErrChatCredentialsChanged):
			writeError(w, http.StatusConflict, "ai_grade_credentials_changed", "批改期间对话模型密钥已撤销或更新，本次成绩未保存。请重新提交或使用自评。")
		case errors.Is(err, repo.ErrResultInputsChanged):
			writeError(w, http.StatusConflict, "ai_grade_inputs_changed", "批改期间题目或评分规则已更新，本次成绩未保存。请刷新试卷后重试。")
		case errors.Is(err, exam.ErrAIGradingExactUnverified):
			writeError(w, http.StatusUnprocessableEntity, "ai_grade_exact_unverified", "此题要求独立验算精确答案，但本次无法验算。请检查答案格式和本地计算 Worker，或使用自评。")
		case errors.Is(err, exam.ErrAIGradingBalance):
			writeError(w, http.StatusPaymentRequired, "ai_grade_insufficient_balance", "对话模型服务商的账户余额不足。请检查服务商账单，或使用一键自评。")
		case errors.Is(err, exam.ErrAIGradingUnavailable):
			writeError(w, http.StatusBadGateway, "ai_grade_unavailable", "AI 批改请求失败，请重试或使用一键自评。")
		case errors.Is(err, exam.ErrAIGradingInvalidResponse):
			writeError(w, http.StatusBadGateway, "ai_grade_invalid_result", "模型返回的成绩无效，请重试或使用一键自评。")
		default:
			writeRepoError(w, err)
		}
		return
	}
	report, _ := s.examEngine().ComputeHeatmap(r.Context(), attempt.CourseID)
	writeJSON(w, http.StatusOK, map[string]any{
		"attempt":         attempt,
		"evolved_mastery": evolved,
		"heatmap":         report,
	})
}

func (s *Server) handleGenerateVariant(w http.ResponseWriter, r *http.Request) {
	mockID := r.PathValue("id")
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var body struct {
		CourseID     string `json:"course_id"`
		QuestionID   string `json:"question_id"`
		ErrorPattern string `json:"error_pattern"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.QuestionID) == "" {
		writeError(w, http.StatusBadRequest, "invalid_payload", "请提供有效的错题 ID。")
		return
	}
	if err := s.checkMockExamCourse(r, mockID, body.CourseID); err != nil {
		writeRepoError(w, err)
		return
	}
	dsKey, _ := s.resolveChatKey()
	variant, err := s.examEngine().GenerateVariantDrill(r.Context(), mockID, body.QuestionID, body.ErrorPattern, dsKey)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, variant)
}

func (s *Server) checkMockExamCourse(r *http.Request, examID, courseID string) error {
	// Older callers identify the course implicitly through the exam ID.
	if courseID == "" {
		return nil
	}
	mock, err := s.deps.Repo.GetMockExam(r.Context(), examID)
	if err != nil {
		return err
	}
	if mock.CourseID != courseID {
		return repo.ErrNotFound
	}
	return nil
}

func (s *Server) handlePatchMastery(w http.ResponseWriter, r *http.Request) {
	courseID := r.PathValue("courseId")
	r.Body = http.MaxBytesReader(w, r.Body, 4*1024)
	var body struct {
		Topic  string `json:"topic"`
		Action string `json:"action"` // force_mastered | force_weak | reset
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "掌握度更新请求体无效。")
		return
	}
	updated, err := s.deps.Repo.UpdateTopicManualOverride(r.Context(), courseID, body.Topic, body.Action)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	report, _ := s.examEngine().ComputeHeatmap(r.Context(), courseID)
	writeJSON(w, http.StatusOK, map[string]any{"mastery": updated, "heatmap": report})
}
