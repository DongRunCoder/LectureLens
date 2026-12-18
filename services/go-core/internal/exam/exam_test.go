package exam

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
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

	_, _, err = eng.SubmitAndEvolve(ctx, mock1.ID, gdQ, "self", "mastered", "", "", "")
	if err != nil {
		t.Fatalf("first gd submit: %v", err)
	}
	_, evolvedGD, err := eng.SubmitAndEvolve(ctx, mock1.ID, gdQ, "self", "mastered", "", "", "")
	if err != nil || len(evolvedGD) != 1 || evolvedGD[0].Status != "mastered" {
		t.Fatalf("expected Gradient Descent to evolve to mastered after 2 correct answers, got %+v err=%v", evolvedGD, err)
	}

	_, evolvedHess, err := eng.SubmitAndEvolve(ctx, mock1.ID, hessQ, "self", "wrong", "", "忘记验证二阶正定条件", "")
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
	att, _, err := aiEng.SubmitAndEvolve(ctx, mock2.ID, mock2.Questions[0].ID, "ai", "", "H is symmetric positive definite...", "", "sk-test")
	if err != nil || att.Outcome != "mastered" || att.Score != 92 {
		t.Fatalf("expected AI grading outcome=mastered score=92, got %+v err=%v", att, err)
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
			PageNo: 1,
			RawText: "CITY UNIVERSITY OF HONG KONG\nQuestion 1.\nConsider the discrete-time dynamical system.\nApply the DP algorithm and compute the optimal policy.\n1. SDSC6007_1_DPintro_print.pdf",
			Keywords: []string{"SDSC6007", "print", "Dynamic Programming"},
		},
		{
			PageNo: 2,
			RawText: "Question 2.\nConsider an undiscounted Markov decision process.\n(a) Estimate state-value functions using first-visit Monte-Carlo method.\n(b) Estimate state-value functions using every-visit Monte-Carlo method.",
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
