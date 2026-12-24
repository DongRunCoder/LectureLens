package exam

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func TestSelfEvolvingMasterySkipsMasteredAndTargetsWeakTopics(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "exam.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	r := repo.New(store)
	ctx := context.Background()
	course, _ := r.CreateCourse(ctx, "CS 229", "Machine Learning", "2026 Fall")
	lec, _ := r.CreateLecture(ctx, course.ID, "Week 4 Optimization", "live")
	_, _ = r.InsertTranscriptSegments(ctx, lec.ID, []repo.TranscriptSegment{
		{StartMS: 60000, EndMS: 65000, RawText: "Remember Hessian Matrix proof will be on the midterm exam."},
	})
	_, _ = r.CreateBookmark(ctx, lec.ID, "confused", 62000, "Hessian Matrix positive definite proof")

	pastDoc, _, _ := r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, DocType: "past_exam", Title: "Midterm2025.pdf", YearTerm: "2025 Fall", FilePath: "m.pdf", SHA256: "s1",
	}, []repo.DocumentPage{
		{PageNo: 1, RawText: "Problem 1: Derive Gradient Descent update rule.\nProblem 2: Prove Hessian Matrix condition.", Keywords: []string{"Gradient Descent", "Hessian Matrix"}},
	})
	_, _ = r.ReplaceDocumentExamItems(ctx, course.ID, pastDoc.ID, []repo.ExamItem{
		{QuestionNo: "Q1", TopicTags: []string{"Gradient Descent"}, QuestionType: "calculation", WeightScore: 2.0, ExtractedStem: "Derive gradient descent step", SourceRef: "2025 Fall Midterm · Q1"},
		{QuestionNo: "Q2", TopicTags: []string{"Hessian Matrix"}, QuestionType: "proof", WeightScore: 2.0, ExtractedStem: "Prove positive definite Hessian guarantees minimum", SourceRef: "2025 Fall Midterm · Q2"},
	})

	eng := NewEngine(r, nil)

	// Step 1: Initial mock exam covers both topics.
	mock1, err := eng.GenerateAdaptiveMockExam(ctx, course.ID, "Round 1", "weakness_sprint", 2, "")
	if err != nil || len(mock1.Questions) != 2 {
		t.Fatalf("round 1 mock failed: err=%v len=%d", err, len(mock1.Questions))
	}

	// Step 2: User nails Gradient Descent twice -> evolves to mastered!
	// User misses Hessian Matrix -> drops to weak + records specific error pattern!
	var gdQ, hessQ string
	for _, q := range mock1.Questions {
		if strings.EqualFold(q.TopicTags[0], "Gradient Descent") {
			gdQ = q.ID
		}
		if strings.EqualFold(q.TopicTags[0], "Hessian Matrix") {
			hessQ = q.ID
		}
	}
	if gdQ == "" || hessQ == "" {
		t.Fatalf("expected both topics in round 1: %+v", mock1.Questions)
	}

	_, _, err = eng.SubmitAndEvolve(ctx, mock1.ID, gdQ, "self", "mastered", "", "", nil)
	if err != nil {
		t.Fatalf("first gd submit: %v", err)
	}
	_, evolvedGD, err := eng.SubmitAndEvolve(ctx, mock1.ID, gdQ, "self", "mastered", "", "", nil)
	if err != nil || len(evolvedGD) != 1 || evolvedGD[0].Status != "mastered" {
		t.Fatalf("expected Gradient Descent to evolve to mastered after 2 correct answers, got %+v err=%v", evolvedGD, err)
	}

	_, evolvedHess, err := eng.SubmitAndEvolve(ctx, mock1.ID, hessQ, "self", "wrong", "", "忘记验证二阶正定条件", nil)
	if err != nil || len(evolvedHess) != 1 || evolvedHess[0].Status != "weak" {
		t.Fatalf("expected Hessian Matrix to drop to weak, got %+v err=%v", evolvedHess, err)
	}

	// Step 3: Next weakness_sprint mock MUST strictly skip mastered Gradient Descent and target weak Hessian Matrix!
	mock2, err := eng.GenerateAdaptiveMockExam(ctx, course.ID, "Round 2 Sprint", "weakness_sprint", 2, "")
	if err != nil {
		t.Fatalf("round 2 sprint failed: %v", err)
	}
	if len(mock2.SkippedMasteredTopics) != 1 || mock2.SkippedMasteredTopics[0] != "Gradient Descent" {
		t.Fatalf("expected Gradient Descent to be skipped, got skipped=%+v", mock2.SkippedMasteredTopics)
	}
	for _, q := range mock2.Questions {
		for _, tag := range q.TopicTags {
			if strings.EqualFold(tag, "Gradient Descent") {
				t.Fatalf("weakness_sprint must NOT include mastered topic Gradient Descent: %+v", q)
			}
		}
		if !strings.Contains(q.TargetedPitfall, "二阶正定条件") {
			t.Fatalf("expected error_pattern injected into targeted pitfall, got %+v", q)
		}
	}

	// Step 4: Verify AI grading path with mock DeepSeek server.
	dsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		content, _ := json.Marshal(map[string]any{
			"score": 92, "outcome": "mastered", "ai_feedback_zh": "推导严谨，已补齐正定条件验证！", "error_pattern": "",
		})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "deepseek-chat", "choices": []map[string]any{{"message": map[string]any{"content": string(content)}}},
			"usage": map[string]any{"prompt_tokens": 100, "prompt_cache_hit_tokens": 0, "completion_tokens": 40},
		})
	}))
	defer dsSrv.Close()

	aiEng := NewEngine(r, llm.NewDeepSeekClient(dsSrv.URL, r))
	vault := secrets.NewVault()
	vault.Set(secrets.ProviderDeepSeek, "sk-test")
	att, _, err := aiEng.SubmitAndEvolve(ctx, mock2.ID, mock2.Questions[0].ID, "ai", "", "H is symmetric positive definite...", "", vault)
	if err != nil || att.Outcome != "mastered" || att.Score != 92 {
		t.Fatalf("expected AI grading outcome=mastered score=92, got %+v err=%v", att, err)
	}
}

func TestAdaptiveExamsIncludeDueMasteredTopicsAndLimitFreshRefreshers(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "exam_due.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "FSRS", "Isolated FSRS test", "")
	if err != nil {
		t.Fatal(err)
	}
	const due, dueManual, fresh = "Due concept", "Due manual concept", "Fresh concept"
	now := time.Now().UTC()
	for _, fixture := range []struct {
		topic  string
		when   time.Time
		manual bool
	}{
		{due, now.Add(-time.Hour), false},
		{dueManual, now.Add(-time.Hour), true},
		{fresh, now.Add(24 * time.Hour), true},
	} {
		if fixture.manual {
			if _, err := r.UpdateTopicManualOverride(ctx, course.ID, fixture.topic, "force_mastered"); err != nil {
				t.Fatal(err)
			}
		} else {
			for range 2 {
				if _, err := r.RecordTutorTopicOutcome(ctx, course.ID, fixture.topic, "mastered", ""); err != nil {
					t.Fatal(err)
				}
			}
		}
		if _, err := store.DB().ExecContext(ctx, `UPDATE topic_mastery SET next_review_at = ? WHERE course_id = ? AND topic = ?`, fixture.when.Format(time.RFC3339), course.ID, fixture.topic); err != nil {
			t.Fatal(err)
		}
	}
	eng := NewEngine(r, nil)
	heatmap, err := eng.ComputeHeatmap(ctx, course.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, topic := range heatmap.Topics {
		wantDue := topic.Topic != fresh
		if topic.MasteryStatus != "mastered" || topic.DueForReview != wantDue || topic.SkipsTargetedPractice() == wantDue || (topic.ActionTag == "mastered_skip") == wantDue {
			t.Fatalf("unexpected review classification for %s: %+v", topic.Topic, topic)
		}
		if topic.Topic == dueManual && topic.ManualOverride != "force_mastered" {
			t.Fatalf("manual mastery classification was lost: %+v", topic)
		}
	}
	for _, mode := range []string{"weakness_sprint", "full_mock"} {
		t.Run(mode, func(t *testing.T) {
			view, err := eng.GenerateAdaptiveMockExam(ctx, course.ID, "", mode, 10, "")
			if err != nil || len(view.Questions) != 10 {
				t.Fatalf("generate 10 questions: %v %+v", err, view)
			}
			found := make(map[string]int)
			for _, q := range view.Questions {
				found[q.TopicTags[0]]++
			}
			freshQuota := 0
			if mode == "full_mock" {
				freshQuota = 1
			}
			if found[due] == 0 || found[dueManual] == 0 || found[fresh] != freshQuota || slices.Contains(view.SkippedMasteredTopics, fresh) != (freshQuota == 0) {
				t.Fatalf("unexpected topic allocation: %v; skipped %v", found, view.SkippedMasteredTopics)
			}
		})
	}

	if _, err := store.DB().ExecContext(ctx, `UPDATE topic_mastery SET next_review_at = ? WHERE course_id = ?`, now.Add(24*time.Hour).Format(time.RFC3339), course.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.GenerateAdaptiveMockExam(ctx, course.ID, "", "weakness_sprint", 10, ""); !errors.Is(err, ErrNoReviewTopics) {
		t.Fatalf("a sprint must not recycle fresh mastered topics: %v", err)
	}
}

func TestAdaptiveExamRejectsAIQuestionsOutsideTheReviewPlan(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "exam_ai_review.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "FSRS-AI", "Isolated AI test", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, topic := range []string{"Due concept", "Fresh concept"} {
		if _, err := r.UpdateTopicManualOverride(ctx, course.ID, topic, "force_mastered"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.DB().ExecContext(ctx, `UPDATE topic_mastery SET next_review_at = '2000-01-01T00:00:00Z' WHERE course_id = ? AND topic = 'Due concept'`, course.ID); err != nil {
		t.Fatal(err)
	}
	var badAI atomic.Bool
	badAI.Store(true)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		var request struct {
			Messages []llm.ChatMessage `json:"messages"`
		}
		var input struct {
			TopicPlan []string `json:"topic_plan"`
		}
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil || len(request.Messages) != 2 {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := json.Unmarshal([]byte(request.Messages[1].Content), &input); err != nil || !slices.Equal(input.TopicPlan, []string{"Due concept", "Due concept"}) {
			t.Errorf("unexpected topic plan %v: %v", input.TopicPlan, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		second := "due CONCEPT"
		if badAI.Load() {
			second = "Fresh concept"
		}
		content, _ := json.Marshal(map[string]any{
			"questions": []MockQuestion{
				{ID: "q1", QuestionNo: "Q1", QuestionType: "calculation", TopicTags: []string{"due CONCEPT"}, Difficulty: "medium", PromptEn: "Find the first derivative of f(x) = x².", PromptZh: "求 f(x) = x² 的一阶导数。"},
				{ID: "q2", QuestionNo: "Q2", QuestionType: "calculation", TopicTags: []string{second}, Difficulty: "medium", PromptEn: "Find the critical point of f(x) = x².", PromptZh: "求 f(x) = x² 的驻点。"},
			},
			"rubric": []MockRubric{
				{QuestionID: "q1", AnswerSummary: "2x", StepsBilingual: []string{"Apply the power rule / 应用幂法则"}},
				{QuestionID: "q2", AnswerSummary: "0", StepsBilingual: []string{"Solve 2x = 0 / 解方程 2x = 0"}},
			},
		})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "deepseek-chat", "choices": []map[string]any{{"message": map[string]any{"content": string(content)}}},
		})
	}))
	defer upstream.Close()
	eng := NewEngine(r, llm.NewDeepSeekClient(upstream.URL, r))
	for _, wantAI := range []bool{false, true} {
		badAI.Store(!wantAI)
		view, err := eng.GenerateAdaptiveMockExam(ctx, course.ID, "", "weakness_sprint", 2, "sk-fixture")
		if err != nil || view.GeneratedAI != wantAI || len(view.Questions) != 2 || calls.Load() == 0 {
			t.Fatalf("generation want AI %t: %v %+v calls %d", wantAI, err, view, calls.Load())
		}
		for _, q := range view.Questions {
			if !slices.Equal(q.TopicTags, []string{"Due concept"}) {
				t.Fatalf("question used a topic outside its plan: %+v", q)
			}
		}
	}
}

func TestAdaptiveExamOnlyPersistsCompleteAIExams(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "exam_ai_complete.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "MATH-MOCK", "Isolated exam", "")
	if err != nil {
		t.Fatal(err)
	}
	const topic = "Matrix multiplication"
	if _, err := r.UpdateTopicManualOverride(ctx, course.ID, topic, "force_weak"); err != nil {
		t.Fatal(err)
	}

	type reply struct {
		Questions []MockQuestion `json:"questions"`
		Rubric    []MockRubric   `json:"rubric"`
	}
	for _, tc := range []struct {
		name       string
		reasoner   func(*reply)
		chat       func(*reply)
		wantSource string
	}{
		{name: "complete reasoner", wantSource: "deepseek-reasoner"},
		{
			name: "chat replaces a topic-only reasoner response",
			reasoner: func(r *reply) {
				for i := range r.Questions {
					r.Questions[i] = MockQuestion{TopicTags: []string{topic}}
				}
				r.Rubric = nil
			},
			wantSource: "deepseek-chat",
		},
		{
			name:     "bad prompts from both models",
			reasoner: func(r *reply) { r.Questions[0].PromptEn = " " },
			chat:     func(r *reply) { r.Questions[1].PromptZh = "" },
		},
		{
			name:     "duplicate ID and duplicate number",
			reasoner: func(r *reply) { r.Questions[1].ID = r.Questions[0].ID },
			chat:     func(r *reply) { r.Questions[1].QuestionNo = r.Questions[0].QuestionNo },
		},
		{
			name:     "mismatched types and duplicate options",
			reasoner: func(r *reply) { r.Questions[2].QuestionType = "conceptual" },
			chat:     func(r *reply) { r.Questions[0].Options[1] = "B. 2 × 4" },
		},
		{
			name:     "empty multiple choice option and incomplete true false options",
			reasoner: func(r *reply) { r.Questions[0].Options[2] = "C. " },
			chat:     func(r *reply) { r.Questions[1].Options = []string{"True"} },
		},
		{
			name:     "duplicate and missing rubrics",
			reasoner: func(r *reply) { r.Rubric[1].QuestionID = r.Rubric[0].QuestionID },
			chat:     func(r *reply) { r.Rubric = r.Rubric[:2] },
		},
		{
			name:     "orphan and blank rubrics",
			reasoner: func(r *reply) { r.Rubric[0].QuestionID = "unknown-question" },
			chat:     func(r *reply) { r.Rubric[0].AnswerSummary = "" },
		},
		{
			name:     "rubrics without usable steps",
			reasoner: func(r *reply) { r.Rubric[0].StepsBilingual = nil },
			chat:     func(r *reply) { r.Rubric[0].StepsBilingual = []string{" "} },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reasonerCalls, chatCalls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				var request struct {
					Model    string            `json:"model"`
					Messages []llm.ChatMessage `json:"messages"`
				}
				var input struct {
					TopicPlan []string `json:"topic_plan"`
					TypePlan  []string `json:"question_type_plan"`
				}
				if err := json.NewDecoder(req.Body).Decode(&request); err != nil || len(request.Messages) != 2 {
					t.Errorf("decode request: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if err := json.Unmarshal([]byte(request.Messages[1].Content), &input); err != nil ||
					!slices.Equal(input.TopicPlan, []string{topic, topic, topic}) ||
					!slices.Equal(input.TypePlan, []string{"multiple_choice", "true_false", "calculation"}) {
					t.Errorf("unexpected plans %+v: %v", input, err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				result := reply{
					Questions: []MockQuestion{
						{ID: "ai-1", QuestionNo: "Q1", QuestionType: "multiple_choice", TopicTags: []string{topic}, Difficulty: "medium",
							PromptEn: "A is 2 × 3 and B is 3 × 4. What dimensions does AB have?", PromptZh: "A 为 2 × 3，B 为 3 × 4。AB 的维度是多少？",
							Options: []string{"A. 2 × 4", "B. 3 × 3", "C. 4 × 2", "D. 3 × 4"}},
						{ID: "ai-2", QuestionNo: "Q2", QuestionType: "true_false", TopicTags: []string{topic}, Difficulty: "medium",
							PromptEn: "Matrix multiplication is associative.", PromptZh: "矩阵乘法满足结合律。", Options: []string{"True", "False"}},
						{ID: "ai-3", QuestionNo: "Q3", QuestionType: "proof", TopicTags: []string{topic}, Difficulty: "medium",
							PromptEn: "Prove that matrix multiplication is associative.", PromptZh: "证明矩阵乘法满足结合律。"},
					},
					Rubric: []MockRubric{
						{QuestionID: "ai-3", AnswerSummary: "Associativity follows from distributing the double sum.",
							StepsBilingual: []string{"Expand products by entries / 将乘积按元素展开", "Reorder the double sum / 交换双重求和顺序"}},
						{QuestionID: "ai-1", AnswerSummary: "A. 2 × 4", StepsBilingual: []string{"Read the outer dimensions / 读取外部维度"}},
						{QuestionID: "ai-2", AnswerSummary: "True", StepsBilingual: []string{"Compare the two double sums / 比较两种双重求和"}},
					},
				}
				switch request.Model {
				case "deepseek-reasoner":
					reasonerCalls.Add(1)
					if tc.reasoner != nil {
						tc.reasoner(&result)
					}
				case "deepseek-chat":
					chatCalls.Add(1)
					if tc.chat != nil {
						tc.chat(&result)
					}
				default:
					t.Errorf("unexpected model %q", request.Model)
				}
				content, _ := json.Marshal(result)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": request.Model, "choices": []map[string]any{{"message": map[string]any{"content": string(content)}}},
				})
			}))
			defer upstream.Close()
			eng := NewEngine(r, llm.NewDeepSeekClient(upstream.URL, r))
			view, err := eng.GenerateAdaptiveMockExamWithOptions(ctx, course.ID, "", "full_mock", 3, MockFormatOptions{MixedFinal: true}, "sk-fixture")
			if err != nil || view.GeneratedAI != (tc.wantSource != "") || len(view.Questions) != 3 || len(view.Rubric) != 3 {
				t.Fatalf("unexpected generated exam: %+v, err %v", view, err)
			}
			wantChat := int32(1)
			if tc.wantSource == "deepseek-reasoner" {
				wantChat = 0
			}
			if reasonerCalls.Load() != 1 || chatCalls.Load() != wantChat {
				t.Fatalf("unexpected fallback sequence: %d reasoner, %d chat", reasonerCalls.Load(), chatCalls.Load())
			}
			persisted, err := r.GetMockExam(ctx, view.ID)
			if err != nil {
				t.Fatal(err)
			}
			reopened := DecodeMockExamView(persisted, nil)
			for i, question := range reopened.Questions {
				if question.PromptEn == "" || question.PromptZh == "" || question.SourceRefs == nil {
					t.Fatalf("question has incomplete display fields: %+v", question)
				}
				matching := reopened.Rubric[i]
				if matching.QuestionID != question.ID || matching.AnswerSummary == "" || len(matching.StepsBilingual) == 0 || matching.CommonMistakes == nil {
					t.Fatalf("question %q has an incomplete rubric: %+v", question.ID, matching)
				}
			}
			wantType := "calculation"
			if tc.wantSource != "" {
				wantType = "proof"
			}
			if reopened.Questions[2].QuestionType != wantType {
				t.Fatalf("question type = %q, want %q", reopened.Questions[2].QuestionType, wantType)
			}
			for _, question := range reopened.Questions {
				attempt, _, err := eng.SubmitAndEvolve(ctx, reopened.ID, question.ID, "self", "partial", "", "", nil)
				if err != nil || attempt.QuestionID != question.ID {
					t.Fatalf("submit question %q: %+v %v", question.ID, attempt, err)
				}
			}
		})
	}
}

func TestMultilineExamExtractionFiltersNoiseAndSupportsMixedFinal(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "exam_multiline.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	r := repo.New(store)
	ctx := context.Background()
	course, _ := r.CreateCourse(ctx, "DSC6007", "Reinforcement Learning", "2026-S1")
	doc, pages, _ := r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, DocType: "past_exam", Title: "practice_set_6007.pdf", YearTerm: "2026-S1", FilePath: "p.pdf", SHA256: "ps1",
	}, []repo.DocumentPage{
		{
			PageNo:   1,
			RawText:  "CITY UNIVERSITY OF HONG KONG\nQuestion 1.\nConsider the discrete-time dynamical system.\nApply the DP algorithm and compute the optimal policy.\n1. SDSC6007_1_DPintro_print.pdf",
			Keywords: []string{"SDSC6007", "print", "Dynamic Programming"},
		},
		{
			PageNo:   2,
			RawText:  "Question 2.\nConsider an undiscounted Markov decision process.\n(a) Estimate state-value functions using first-visit Monte-Carlo method.\n(b) Estimate state-value functions using every-visit Monte-Carlo method.",
			Keywords: []string{"print", "clint", "Monte Carlo"},
		},
	})

	eng := NewEngine(r, nil)
	items, err := eng.ExtractDocumentItems(ctx, course.ID, doc, pages, "")
	if err != nil {
		t.Fatalf("extract failed: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected exactly 2 multiline questions, got %d: %+v", len(items), items)
	}
	if items[0].QuestionType != "calculation" || items[1].QuestionType != "calculation" {
		t.Fatalf("expected both calculation questions, got %s & %s", items[0].QuestionType, items[1].QuestionType)
	}
	for _, it := range items {
		for _, tag := range it.TopicTags {
			if strings.EqualFold(tag, "print") || strings.EqualFold(tag, "SDSC6007") || strings.EqualFold(tag, "clint") {
				t.Fatalf("noise tag %q leaked into exam item: %+v", tag, it)
			}
		}
	}

	mixed, err := eng.GenerateAdaptiveMockExamWithOptions(ctx, course.ID, "", "full_mock", 6, MockFormatOptions{MixedFinal: true}, "")
	if err != nil || len(mixed.Questions) != 6 {
		t.Fatalf("mixed final generation failed: err=%v len=%d", err, len(mixed.Questions))
	}
	typeSet := map[string]bool{}
	for _, q := range mixed.Questions {
		typeSet[q.QuestionType] = true
	}
	if !typeSet["multiple_choice"] || !typeSet["true_false"] || !typeSet["calculation"] {
		t.Fatalf("expected multiple_choice + true_false + calculation mix, got %+v", typeSet)
	}
}

func TestAIGradingOnlyPersistsValidGrades(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "exam_grades.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	ctx := context.Background()
	course, err := r.CreateCourse(ctx, "MA 202", "Numerical Analysis", "2026 Fall")
	if err != nil {
		t.Fatal(err)
	}
	exam, err := NewEngine(r, nil).GenerateAdaptiveMockExam(ctx, course.ID, "", "weakness_sprint", 1, "")
	if err != nil {
		t.Fatal(err)
	}
	question := exam.Questions[0]
	for _, tc := range []struct {
		name    string
		answer  string
		key     string
		status  int
		content string
		wantErr error
	}{
		{name: "blank answer", answer: " ", key: "sk-test", wantErr: ErrAIGradingRequiresAnswer},
		{name: "unconfigured", answer: "Attempted solution", wantErr: ErrAIGradingUnconfigured},
		{name: "upstream rejection", answer: "Attempted solution", key: "sk-test", status: http.StatusUnauthorized, wantErr: ErrAIGradingUnavailable},
		{name: "upstream balance rejection", answer: "Attempted solution", key: "sk-test", status: http.StatusBadRequest, wantErr: ErrAIGradingBalance},
		{name: "empty model content", answer: "Attempted solution", key: "sk-test", status: http.StatusOK, wantErr: ErrAIGradingInvalidResponse},
		{name: "missing score", answer: "Attempted solution", key: "sk-test", status: http.StatusOK, content: `{"outcome":"wrong"}`, wantErr: ErrAIGradingInvalidResponse},
		{name: "invalid score", answer: "Attempted solution", key: "sk-test", status: http.StatusOK, content: `{"score":101}`, wantErr: ErrAIGradingInvalidResponse},
		{name: "contradictory outcome", answer: "Attempted solution", key: "sk-test", status: http.StatusOK, content: `{"score":0,"outcome":"mastered"}`, wantErr: ErrAIGradingInvalidResponse},
		{name: "valid zero", answer: "Attempted solution", key: "sk-test", status: http.StatusOK, content: `{"score":0,"outcome":"wrong","ai_feedback_zh":"答案不正确"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.status == 0 {
					t.Error("unexpected upstream request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.WriteHeader(tc.status)
				if tc.wantErr == ErrAIGradingBalance {
					_, _ = w.Write([]byte(`{"error":{"code":"Arrearage","message":"Access denied, please check account status."}}`))
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model":   "deepseek-chat",
					"choices": []map[string]any{{"message": map[string]any{"content": tc.content}}},
				})
			}))
			defer upstream.Close()
			eng := NewEngine(r, llm.NewDeepSeekClient(upstream.URL, r))
			vault := secrets.NewVault()
			vault.Set(secrets.ProviderDeepSeek, tc.key)
			// A supplied self-grade must not substitute for a failed AI request.
			attempt, _, err := eng.SubmitAndEvolve(ctx, exam.ID, question.ID, "ai", "mastered", tc.answer, "", vault)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("AI grading error = %v, want %v", err, tc.wantErr)
			}
			attempts, err := r.ListPracticeAttempts(ctx, exam.ID)
			if err != nil {
				t.Fatal(err)
			}
			mastery, err := r.ListTopicMastery(ctx, course.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantErr != nil {
				if len(attempts) != 0 || len(mastery) != 0 {
					t.Fatalf("failed grading changed local records: attempts=%+v mastery=%+v", attempts, mastery)
				}
			} else if attempt.Outcome != "wrong" || attempt.Score != 0 || len(attempts) != 1 ||
				attempts[0].Score != 0 || len(mastery) != 1 || mastery[0].WrongCount != 1 {
				t.Fatalf("valid zero was not recorded exactly: attempt=%+v attempts=%+v mastery=%+v", attempt, attempts, mastery)
			}
		})
	}
}

func TestAIGradingHonorsExactFinalAnswerRubric(t *testing.T) {
	for _, tc := range []struct {
		name, promptEn, promptZh string
		rubricStep, answer       string
		variant, matched         bool
		content, wantOutcome     string
		wantScore                float64
		exactFlag, unavailable   bool
		reference                string
		wantFeedback, wantError  string
	}{
		{
			name: "ordinary exact mismatch with full credit", promptEn: "Calculate 2+2. Only the exact final value gets points.",
			answer: "9", content: `{"score":100,"outcome":"mastered","codeact_status":"mismatched"}`,
		},
		{
			name: "variant exact mismatch with partial credit", promptZh: "求 2+2，只按精确的最终答案评分。",
			answer: "9", variant: true, content: `{"score":60,"outcome":"partial","codeact_status":"mismatched"}`,
		},
		{
			name: "exact match with zero credit", promptEn: "Calculate 2+2. Give only the final dimensionless number.",
			answer: "4", matched: true, content: `{"score":0,"outcome":"wrong","codeact_status":"matched"}`,
		},
		{
			name: "exact mismatch scored correctly", promptEn: "Calculate 2+2. Give only the exact final answer.",
			answer: "9", content: `{"score":0,"outcome":"wrong","codeact_status":"mismatched","ai_feedback_zh":"答案正确","error_pattern":"错误的原因"}`,
			wantOutcome: "wrong", wantFeedback: "最终数值与参考答案不一致", wantError: "最终数值与参考答案不一致",
		},
		{
			name: "exact match scored correctly", promptEn: "Calculate 2+2. Give only the exact final answer.",
			answer: "4", matched: true, content: `{"score":100,"outcome":"mastered","codeact_status":"matched","ai_feedback_zh":"答案错误","error_pattern":"错在最终答案"}`,
			wantOutcome: "mastered", wantScore: 100, wantFeedback: "最终数值与参考答案一致",
		},
		{
			name: "rounding accepted by the saved rubric", promptEn: "Calculate 2+2. Give only the final result.",
			rubricStep: "Accept values within a tolerance of 0.1.", answer: "4.01",
			content: `{"score":100,"outcome":"mastered","codeact_status":"mismatched"}`, wantOutcome: "mastered", wantScore: 100,
		},
		{
			name: "method credit accepted by the saved rubric", promptEn: "Calculate 2+2. Give only the final answer.",
			rubricStep: "Allow partial credit for correct reasoning even when the final number is wrong.", answer: "5",
			content: `{"score":60,"outcome":"partial","codeact_status":"mismatched"}`, wantOutcome: "partial", wantScore: 60,
		},
		{
			name: "general scalar question retains method assessment", promptEn: "Calculate 2+2 and show your work.",
			answer: "5", content: `{"score":70,"outcome":"partial","codeact_status":"mismatched"}`, wantOutcome: "partial", wantScore: 70,
		},
		{
			name: "structured exact rubric also requires CodeAct", promptEn: "Calculate 2+2.",
			answer: "9", exactFlag: true, content: `{"score":100,"outcome":"mastered","codeact_status":"mismatched"}`,
		},
		{
			name: "exact rubric with unavailable Worker", promptEn: "Calculate 2+2.",
			answer: "9", exactFlag: true, unavailable: true,
		},
		{
			name: "explicit exact rule with non-scalar reference", promptEn: "Calculate 2+2.",
			answer: "9", exactFlag: true, reference: "The result is 4",
		},
		{
			name: "legacy exact rule with non-scalar reference", promptEn: "Calculate 2+2. Only the exact final value gets points.",
			answer: "9", reference: "The result is 4",
		},
		{
			name: "declared tolerance overrides a structured exact flag", promptEn: "Calculate 2+2.",
			answer: "4.01", exactFlag: true, rubricStep: "Accept values within a tolerance of 0.1.",
			content: `{"score":100,"outcome":"mastered","codeact_status":"mismatched"}`, wantOutcome: "mastered", wantScore: 100,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := db.Open(filepath.Join(t.TempDir(), "exact_grade.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			r := repo.New(store)
			ctx := context.Background()
			course, err := r.CreateCourse(ctx, "ARITH", "Arithmetic", "")
			if err != nil {
				t.Fatal(err)
			}
			question := MockQuestion{ID: "q1", QuestionType: "calculation", TopicTags: []string{"Arithmetic"},
				PromptEn: tc.promptEn, PromptZh: tc.promptZh}
			rubric := MockRubric{QuestionID: question.ID, AnswerSummary: nonEmptyStr(tc.reference, "4"),
				StepsBilingual: []string{tc.rubricStep}, ExactFinalAnswer: tc.exactFlag}
			questionsJSON, _ := json.Marshal([]MockQuestion{question})
			rubricsJSON, _ := json.Marshal([]MockRubric{rubric})
			paper, err := r.CreateMockExam(ctx, repo.MockExam{
				CourseID: course.ID, Title: "Exact grading", QuestionsJSON: string(questionsJSON), RubricJSON: string(rubricsJSON),
			})
			if err != nil {
				t.Fatal(err)
			}
			questionID := question.ID
			if tc.variant {
				questionJSON, _ := json.Marshal(question)
				rubricJSON, _ := json.Marshal(rubric)
				row, err := r.CreateMockExamVariant(ctx, repo.MockExamVariant{
					MockExamID: paper.ID, SourceQuestionID: question.ID, QuestionJSON: string(questionJSON), RubricJSON: string(rubricJSON),
				})
				if err != nil {
					t.Fatal(err)
				}
				questionID = row.ID
			}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.unavailable || tc.reference != "" {
					t.Error("the provider must not grade an exact answer without CodeAct evidence")
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model":   "deepseek-chat",
					"choices": []map[string]any{{"message": map[string]any{"content": tc.content}}},
				})
			}))
			defer upstream.Close()
			sandbox := agent.NewWorkerSandbox(gradingWorkerPosterFunc(func(_ context.Context, _ string, payload, out any) error {
				if tc.reference != "" {
					t.Error("the Worker must not be called with an unsupported reference")
				}
				if tc.unavailable {
					return errors.New("fixture worker offline")
				}
				code := payload.(map[string]any)["code"].(string)
				if !strings.Contains(code, `Fraction("4")`) || !strings.Contains(code, `Fraction("`+tc.answer+`")`) {
					t.Errorf("fixture comparison missing reference or submitted value: %s", code)
				}
				result, _ := json.Marshal(map[string]bool{"matched": tc.matched})
				*out.(*agent.SandboxResult) = agent.SandboxResult{Passed: true, Stdout: string(result)}
				return nil
			}))
			eng := NewEngine(r, llm.NewDeepSeekClient(upstream.URL, r)).WithGradingSandbox(sandbox)
			vault := secrets.NewVault()
			vault.Set(secrets.ProviderDeepSeek, "sk-fixture-exact-grade")
			attempt, _, gradeErr := eng.SubmitAndEvolve(ctx, paper.ID, questionID, "ai", "", tc.answer, "", vault)
			attempts, err := r.ListPracticeAttempts(ctx, paper.ID)
			if err != nil {
				t.Fatal(err)
			}
			mastery, err := r.ListTopicMastery(ctx, course.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantOutcome == "" {
				wantErr := ErrAIGradingInvalidResponse
				if tc.unavailable || tc.reference != "" {
					wantErr = ErrAIGradingExactUnverified
				}
				if !errors.Is(gradeErr, wantErr) || len(attempts) != 0 || len(mastery) != 0 {
					t.Fatalf("conflicting grade must not change attempts or FSRS: err=%v attempts=%+v mastery=%+v", gradeErr, attempts, mastery)
				}
			} else if gradeErr != nil || attempt.Outcome != tc.wantOutcome || attempt.Score != tc.wantScore ||
				len(attempts) != 1 || attempts[0].QuestionID != questionID || len(mastery) != 1 || mastery[0].Attempts != 1 {
				t.Fatalf("valid grade not applied once: err=%v attempt=%+v attempts=%+v mastery=%+v", gradeErr, attempt, attempts, mastery)
			} else if tc.wantFeedback != "" && (!strings.Contains(attempts[0].AIFeedback, tc.wantFeedback) ||
				attempts[0].ErrorPattern != tc.wantError) {
				t.Fatalf("saved exact grade feedback must agree with CodeAct: %+v", attempts[0])
			}
		})
	}
}

func TestExamExtractionDoesNotOverwriteExistingRevision(t *testing.T) {
	st, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	r := repo.New(st)
	c, _ := r.CreateCourse(ctx, "Exam", "Test", "")
	d, pages, e := r.CreateDocumentWithPages(ctx, repo.Document{CourseID: c.ID, DocType: "past_exam", Title: "quiz", SHA256: "123"}, []repo.DocumentPage{{PageNo: 1, RawText: "Question 1. Compute the derivative of x squared."}})
	if e != nil {
		t.Fatal(e)
	}
	eng := NewEngine(r, nil)
	first, e := eng.ExtractDocumentItems(ctx, c.ID, d, pages, "")
	if e != nil || len(first) == 0 {
		t.Fatal(e, first)
	}
	again, e := eng.ExtractDocumentItems(ctx, c.ID, d, pages, "")
	if e != nil || len(again) == 0 || again[0].ID != first[0].ID {
		t.Fatal("rewrote extraction", e, again)
	}
	manual, e := r.ReplaceDocumentExamItems(ctx, c.ID, d.ID, []repo.ExamItem{{QuestionNo: "Q4", QuestionType: "proof", ExtractedStem: "human-reviewed"}})
	if e != nil || len(manual) != 1 {
		t.Fatal(e, manual)
	}
	again, e = eng.ExtractDocumentItems(ctx, c.ID, d, pages, "")
	if e != nil || len(again) != 1 || again[0].ID != manual[0].ID {
		t.Fatal("lost reviewed item")
	}
}
