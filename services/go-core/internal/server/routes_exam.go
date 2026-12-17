package server

import (
	"encoding/json"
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
		mocks = append(mocks, exam.DecodeMockExamView(m, attempts))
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
	pages, err := s.deps.Repo.ListDocumentPages(r.Context(), doc.ID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	dsKey, _ := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	items, err := s.examEngine().ExtractDocumentItems(r.Context(), courseID, doc, pages, dsKey)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	report, _ := s.examEngine().ComputeHeatmap(r.Context(), courseID)
	writeJSON(w, http.StatusOK, map[string]any{"extracted_count": len(items), "items": items, "heatmap": report})
}

func (s *Server) handleAnalyzeExam(w http.ResponseWriter, r *http.Request) {
	courseID := r.PathValue("courseId")
	dsKey, _ := s.deps.Vault.Get(secrets.ProviderDeepSeek)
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
		Title         string `json:"title"`
		Mode          string `json:"mode"` // weakness_sprint | full_mock
		QuestionCount int    `json:"question_count"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	dsKey, _ := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	view, err := s.examEngine().GenerateAdaptiveMockExam(r.Context(), courseID, body.Title, body.Mode, body.QuestionCount, dsKey)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

func (s *Server) handleSubmitMockAttempt(w http.ResponseWriter, r *http.Request) {
	mockID := r.PathValue("id")
	r.Body = http.MaxBytesReader(w, r.Body, 32*1024)
	var body struct {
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
	dsKey, _ := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	attempt, evolved, err := s.examEngine().SubmitAndEvolve(
		r.Context(), mockID, body.QuestionID, body.GradingMode, body.Outcome, body.UserAnswer, body.ErrorPattern, dsKey,
	)
	if err != nil {
		writeRepoError(w, err)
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
		QuestionID   string `json:"question_id"`
		ErrorPattern string `json:"error_pattern"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.QuestionID) == "" {
		writeError(w, http.StatusBadRequest, "invalid_payload", "请提供有效的错题 ID。")
		return
	}
	dsKey, _ := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	q, rb, err := s.examEngine().GenerateVariantDrill(r.Context(), mockID, body.QuestionID, body.ErrorPattern, dsKey)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"question": q, "rubric": rb})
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
