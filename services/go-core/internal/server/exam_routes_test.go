package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/exam"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func TestExamRoutesAdaptiveMasteryOverrideAndVariant(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "exam_routes.db")
	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	r := repo.New(store)
	api := New(Dependencies{
		Store: store,
		Repo:  r,
		Vault: secrets.NewVault(),
		Token: "tok-exam",
	})
	ts := httptest.NewServer(api.Handler())
	defer ts.Close()

	doJSON := func(method, path string, body any) *http.Response {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req, _ := http.NewRequest(method, ts.URL+path, &buf)
		req.Header.Set("Authorization", "Bearer tok-exam")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		return resp
	}

	course, _ := r.CreateCourse(context.Background(), "STAT 110", "Probability", "2026 Fall")
	doc, _, _ := r.CreateDocumentWithPages(context.Background(), repo.Document{
		CourseID: course.ID, DocType: "past_exam", Title: "Final2025.pdf", YearTerm: "2025 Fall", FilePath: "f.pdf", SHA256: "h1",
	}, []repo.DocumentPage{{PageNo: 1, RawText: "Problem 1: Bayes Theorem\nProblem 2: Markov Chains"}})
	_, _ = r.ReplaceDocumentExamItems(context.Background(), course.ID, doc.ID, []repo.ExamItem{
		{QuestionNo: "Q1", TopicTags: []string{"Bayes Theorem"}, QuestionType: "calculation", WeightScore: 2, ExtractedStem: "Compute posterior probability", SourceRef: "2025 Final · Q1"},
		{QuestionNo: "Q2", TopicTags: []string{"Markov Chains"}, QuestionType: "proof", WeightScore: 2, ExtractedStem: "Find stationary distribution", SourceRef: "2025 Final · Q2"},
	})

	// 1. Manual override: mark Bayes Theorem as mastered.
	ovResp := doJSON(http.MethodPatch, "/api/v1/courses/"+course.ID+"/mastery", map[string]string{
		"topic": "Bayes Theorem", "action": "force_mastered",
	})
	ovResp.Body.Close()
	if ovResp.StatusCode != http.StatusOK {
		t.Fatalf("mastery override failed: %d", ovResp.StatusCode)
	}

	// 2. Generate weakness_sprint mock exam -> skips Bayes Theorem!
	mResp := doJSON(http.MethodPost, "/api/v1/courses/"+course.ID+"/exam/mock", map[string]any{
		"mode": "weakness_sprint", "question_count": 2,
	})
	var mockView exam.MockExamView
	_ = json.NewDecoder(mResp.Body).Decode(&mockView)
	mResp.Body.Close()
	if mResp.StatusCode != http.StatusCreated || len(mockView.SkippedMasteredTopics) != 1 || mockView.SkippedMasteredTopics[0] != "Bayes Theorem" {
		t.Fatalf("expected Bayes Theorem skipped, got status=%d view=%+v", mResp.StatusCode, mockView)
	}

	unconfigured := doJSON(http.MethodPost, "/api/v1/mock-exams/"+mockView.ID+"/submit", map[string]any{
		"question_id": mockView.Questions[0].ID, "grading_mode": "ai", "user_answer": "Attempted solution",
	})
	var errorBody struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.NewDecoder(unconfigured.Body).Decode(&errorBody)
	unconfigured.Body.Close()
	if unconfigured.StatusCode != http.StatusBadRequest || errorBody.Error.Code != "ai_grade_unconfigured" {
		t.Fatalf("unconfigured AI grading should ask for setup: status=%d error=%+v", unconfigured.StatusCode, errorBody)
	}

	// 3. Submit wrong feedback on Markov Chains -> evolves mastery & generates variant drill!
	subResp := doJSON(http.MethodPost, "/api/v1/mock-exams/"+mockView.ID+"/submit", map[string]any{
		"question_id":   mockView.Questions[0].ID,
		"grading_mode":  "self",
		"outcome":       "wrong",
		"error_pattern": "忘记平稳分布概率和为 1 约束",
	})
	subResp.Body.Close()
	if subResp.StatusCode != http.StatusOK {
		t.Fatalf("submit failed: %d", subResp.StatusCode)
	}

	varResp := doJSON(http.MethodPost, "/api/v1/mock-exams/"+mockView.ID+"/variant", map[string]any{
		"question_id":   mockView.Questions[0].ID,
		"error_pattern": "忘记平稳分布概率和为 1 约束",
	})
	var varOut exam.MockVariant
	_ = json.NewDecoder(varResp.Body).Decode(&varOut)
	varResp.Body.Close()
	if varResp.StatusCode != http.StatusOK || varOut.Question.ID == "" || varOut.GeneratedAI ||
		varOut.SourceQuestionID != mockView.Questions[0].ID || varOut.Rubric.QuestionID != varOut.Question.ID {
		t.Fatalf("variant failed: status=%d out=%+v", varResp.StatusCode, varOut)
	}
	if !strings.Contains(varOut.Question.PromptEn, mockView.Questions[0].PromptEn) ||
		strings.Contains(varOut.Question.PromptEn, "modified boundary assumptions") {
		t.Fatalf("expected a variant built around a supplied scenario: %s", varOut.Question.PromptEn)
	}
	variantSubmit := doJSON(http.MethodPost, "/api/v1/mock-exams/"+mockView.ID+"/submit", map[string]string{
		"course_id": course.ID, "question_id": varOut.Question.ID, "grading_mode": "self",
		"outcome": "partial", "user_answer": "Check normalization before accepting the steady state.",
	})
	if variantSubmit.StatusCode != http.StatusOK {
		variantSubmit.Body.Close()
		t.Fatalf("submit variant failed: %d", variantSubmit.StatusCode)
	}
	var variantResult struct {
		Attempt repo.PracticeAttempt `json:"attempt"`
	}
	if err := json.NewDecoder(variantSubmit.Body).Decode(&variantResult); err != nil {
		t.Fatal(err)
	}
	variantSubmit.Body.Close()
	if variantResult.Attempt.QuestionID != varOut.Question.ID || variantResult.Attempt.Outcome != "partial" ||
		variantResult.Attempt.CourseID != course.ID || len(variantResult.Attempt.TopicTags) != 1 ||
		variantResult.Attempt.TopicTags[0] != "Markov Chains" {
		t.Fatalf("variant result was not scoped to its own question: %+v", variantResult.Attempt)
	}

	other, err := r.CreateMockExam(context.Background(), repo.MockExam{CourseID: course.ID})
	if err != nil {
		t.Fatal(err)
	}
	wrongExam := doJSON(http.MethodPost, "/api/v1/mock-exams/"+other.ID+"/submit", map[string]string{
		"course_id": course.ID, "question_id": varOut.Question.ID, "outcome": "mastered",
	})
	wrongExam.Body.Close()
	if wrongExam.StatusCode != http.StatusNotFound {
		t.Fatalf("variant accepted by another exam: %d", wrongExam.StatusCode)
	}
	wrongCourse := doJSON(http.MethodPost, "/api/v1/mock-exams/"+mockView.ID+"/submit", map[string]string{
		"course_id": "different-course", "question_id": varOut.Question.ID, "outcome": "mastered",
	})
	wrongCourse.Body.Close()
	if wrongCourse.StatusCode != http.StatusNotFound {
		t.Fatalf("variant accepted by another course: %d", wrongCourse.StatusCode)
	}

	const aiPrompt = "For a two-state Markov chain with transition probabilities p=0.2 and q=0.3, find the stationary distribution."
	const aiRubric = "Stationary distribution (0.6, 0.4), including normalization."
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var payload struct {
			Model    string            `json:"model"`
			Messages []llm.ChatMessage `json:"messages"`
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil || len(payload.Messages) < 2 {
			http.Error(w, "invalid local request", http.StatusBadRequest)
			return
		}
		var content []byte
		switch {
		case payload.Model == "deepseek-reasoner":
			// The initial model sends a stem without a rubric.
			content = []byte(`{"question":{"prompt_en":"Incomplete variant"}}`)
		case strings.Contains(payload.Messages[0].Content, "Generate one self-contained"):
			content, _ = json.Marshal(exam.MockVariant{
				Question: exam.MockQuestion{ID: "v", QuestionType: "calculation", TopicTags: []string{"Markov Chains"}, PromptEn: aiPrompt, PromptZh: "求新的两状态链的平稳分布。"},
				Rubric:   exam.MockRubric{QuestionID: "v", AnswerSummary: aiRubric, StepsBilingual: []string{"Solve balance and normalization."}},
			})
		default:
			var input struct {
				Question exam.MockQuestion `json:"question"`
				Rubric   exam.MockRubric   `json:"rubric"`
				Answer   string            `json:"student_answer"`
			}
			if err := json.Unmarshal([]byte(payload.Messages[1].Content), &input); err != nil ||
				input.Question.PromptEn != aiPrompt || input.Rubric.AnswerSummary != aiRubric ||
				input.Rubric.QuestionID != input.Question.ID || input.Answer != "(0.6, 0.4)" {
				t.Errorf("AI grading did not receive the saved variant and rubric: %+v, %v", input, err)
				http.Error(w, "wrong local grade fixture", http.StatusBadRequest)
				return
			}
			content = []byte(`{"score":95,"outcome":"mastered","ai_feedback_zh":"变式正确。"}`)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": string(content)}}},
		})
	}))
	defer provider.Close()
	ts.Close()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	r = repo.New(reopened)
	vault := secrets.NewVault()
	vault.Set(secrets.ProviderDeepSeek, "isolated-fixture-key")
	ts = httptest.NewServer(New(Dependencies{
		Store: reopened, Repo: r, Vault: vault, Token: "tok-exam", DeepSeek: llm.NewDeepSeekClient(provider.URL, r),
	}).Handler())
	defer ts.Close()

	aiResp := doJSON(http.MethodPost, "/api/v1/mock-exams/"+mockView.ID+"/variant", map[string]string{
		"course_id": course.ID, "question_id": varOut.SourceQuestionID,
	})
	var aiVariant exam.MockVariant
	if err := json.NewDecoder(aiResp.Body).Decode(&aiVariant); err != nil {
		t.Fatal(err)
	}
	aiResp.Body.Close()
	if aiResp.StatusCode != http.StatusOK || !aiVariant.GeneratedAI || aiVariant.Question.ID == varOut.Question.ID || aiVariant.Question.PromptEn != aiPrompt {
		t.Fatalf("invalid reasoner did not fall back to validated chat variant: %d %+v", aiResp.StatusCode, aiVariant)
	}
	aiSubmit := doJSON(http.MethodPost, "/api/v1/mock-exams/"+mockView.ID+"/submit", map[string]string{
		"course_id": course.ID, "question_id": aiVariant.Question.ID, "grading_mode": "ai", "user_answer": "(0.6, 0.4)",
	})
	var aiResult struct {
		Attempt repo.PracticeAttempt `json:"attempt"`
	}
	if err := json.NewDecoder(aiSubmit.Body).Decode(&aiResult); err != nil {
		t.Fatal(err)
	}
	aiSubmit.Body.Close()
	if aiSubmit.StatusCode != http.StatusOK || aiResult.Attempt.QuestionID != aiVariant.Question.ID || aiResult.Attempt.Score != 95 ||
		aiResult.Attempt.AIFeedback != "变式正确。" {
		t.Fatalf("AI did not grade the persisted variant: %d %+v", aiSubmit.StatusCode, aiResult.Attempt)
	}
	retry := doJSON(http.MethodPost, "/api/v1/mock-exams/"+mockView.ID+"/submit", map[string]string{
		"course_id": course.ID, "question_id": varOut.Question.ID, "outcome": "mastered",
	})
	retry.Body.Close()
	if retry.StatusCode != http.StatusOK {
		t.Fatalf("persisted offline variant could not be answered again: %d", retry.StatusCode)
	}
	// The database timestamps answers to the second. Simulate fast submissions
	// in the same second so the newest feedback must still appear first.
	if _, err := reopened.DB().Exec(`UPDATE practice_attempts SET created_at = '2026-11-01T03:04:05Z' WHERE mock_exam_id = ?`, mockView.ID); err != nil {
		t.Fatal(err)
	}

	// 4. Dashboard preserves original questions, both generated variants, and each attempt.
	dashResp := doJSON(http.MethodGet, "/api/v1/courses/"+course.ID+"/exam/dashboard", nil)
	var dash struct {
		Exams []exam.MockExamView `json:"mock_exams"`
	}
	if err := json.NewDecoder(dashResp.Body).Decode(&dash); err != nil {
		t.Fatal(err)
	}
	dashResp.Body.Close()
	if dashResp.StatusCode != http.StatusOK {
		t.Fatalf("dashboard failed: %d", dashResp.StatusCode)
	}
	for _, reopenedExam := range dash.Exams {
		if reopenedExam.ID != mockView.ID {
			continue
		}
		if len(reopenedExam.Questions) != len(mockView.Questions) || len(reopenedExam.Variants) != 2 ||
			reopenedExam.Variants[0].Question.ID != varOut.Question.ID || reopenedExam.Variants[1].Question.ID != aiVariant.Question.ID ||
			len(reopenedExam.Attempts) != 4 || reopenedExam.Attempts[0].QuestionID != varOut.Question.ID ||
			reopenedExam.Attempts[0].Outcome != "mastered" || reopenedExam.Attempts[1].ID != aiResult.Attempt.ID {
			t.Fatalf("dashboard lost variant state: %+v", reopenedExam)
		}
		return
	}
	t.Fatal("original exam missing from dashboard")
}

func TestQueuedMockIsUniqueAndResumes(t *testing.T) {
	st, e := db.Open(filepath.Join(t.TempDir(), "mock.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer st.Close()
	api := New(Dependencies{Store: st, Token: "tok"})
	r, ctx := api.deps.Repo, t.Context()
	c, _ := r.CreateCourse(ctx, "M", "Test", "")
	send := func(path string, code int) string {
		req := httptest.NewRequest("POST", "/api/v1/"+path, strings.NewReader(`{"mode":"full_mock","question_count":3,"request_id":"mock-1"}`))
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Prefer", "respond-async")
		res := httptest.NewRecorder()
		api.Handler().ServeHTTP(res, req)
		if res.Code != code {
			t.Fatal(res.Code, res.Body)
		}
		var reply struct {
			ID string `json:"job_id"`
		}
		_ = json.Unmarshal(res.Body.Bytes(), &reply)
		return reply.ID
	}
	route := "courses/" + c.ID + "/exam/mock"
	id := send(route, 202)
	if id == "" || id != send(route, 202) {
		t.Fatal("duplicate producer")
	}
	send("jobs/"+id+"/pause", 200)
	if list, _ := r.ListMockExams(ctx, c.ID); len(list) > 0 {
		t.Fatal(list)
	}
	send("jobs/"+id+"/resume", 200)
	api.processBatch(ctx, id)
	api.processBatch(ctx, id)
	j, e := r.GetJob(ctx, id)
	list, _ := r.ListMockExams(ctx, c.ID)
	if e != nil || j.State != "done" || len(list) != 1 || list[0].ID != j.ResultRef || j.ProgressCurrent != j.ProgressTotal {
		t.Fatal(j, len(list), e)
	}
	if id != send(route, 202) {
		t.Fatal("lost request identity")
	}
}

func TestExpiredMockLeaseCannotPublish(t *testing.T) {
	st, e := db.Open(":memory:")
	if e != nil {
		t.Fatal(e)
	}
	defer st.Close()
	api := New(Dependencies{Store: st, Token: "tok"})
	r, ctx := api.deps.Repo, t.Context()
	c, _ := r.CreateCourse(ctx, "M", "Test", "")
	j, e := r.ScheduleBatch(ctx, repo.JobSpec{Type: repo.MockJob, Target: c.ID, Parameters: "{}", Total: 100}, false)
	if e != nil {
		t.Fatal(e)
	}
	stale, e := r.ClaimJob(ctx, j.ID, time.Millisecond)
	if e != nil {
		t.Fatal(e)
	}
	time.Sleep(4 * time.Millisecond)
	api.processBatch(ctx, j.ID)
	if _, e := r.CreateMockExam(repo.WithBatch(ctx, stale, nil), repo.MockExam{CourseID: c.ID, QuestionsJSON: "[]", RubricJSON: "[]"}); e == nil {
		t.Fatal("stale persisted")
	}
	if list, _ := r.ListMockExams(ctx, c.ID); len(list) != 1 {
		t.Fatal(list)
	}
}
