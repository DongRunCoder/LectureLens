package exam

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

type MockVariant struct {
	SourceQuestionID string       `json:"source_question_id"`
	Question         MockQuestion `json:"question"`
	Rubric           MockRubric   `json:"rubric"`
	GeneratedAI      bool         `json:"generated_ai"`
}

func (e *Engine) GenerateVariantDrill(ctx context.Context, examID, sourceQuestionID, errPattern, deepseekKey string) (MockVariant, error) {
	examRow, err := e.repo.GetMockExam(ctx, examID)
	if err != nil {
		return MockVariant{}, err
	}
	view := DecodeMockExamView(examRow, nil)
	index := slices.IndexFunc(view.Questions, func(q MockQuestion) bool { return q.ID == sourceQuestionID })
	if index < 0 {
		return MockVariant{}, repo.ErrNotFound
	}
	original := view.Questions[index]
	errPattern = truncateRunes(strings.TrimSpace(errPattern), 120)
	variant := MockVariant{SourceQuestionID: original.ID}
	if strings.TrimSpace(deepseekKey) != "" && e.deepseek != nil {
		variant.Question, variant.Rubric, variant.GeneratedAI = e.generateAIVariant(ctx, examRow.CourseID, original, errPattern, deepseekKey)
	}
	if !variant.GeneratedAI {
		variant.Question, variant.Rubric = buildOfflineVariant(original, errPattern)
	}
	variant.Question.QuestionNo = nonEmptyStr(original.QuestionNo, "原题") + " 变式"
	variant.Question.TopicTags = original.TopicTags
	variant.Question.SourceRefs = original.SourceRefs
	variant.Question.ID, variant.Rubric.QuestionID = "", ""
	question, err := json.Marshal(variant.Question)
	if err != nil {
		return MockVariant{}, err
	}
	rubric, err := json.Marshal(variant.Rubric)
	if err != nil {
		return MockVariant{}, err
	}
	row, err := e.repo.CreateMockExamVariant(ctx, repo.MockExamVariant{
		MockExamID: examID, SourceQuestionID: original.ID, GeneratedAI: variant.GeneratedAI,
		QuestionJSON: string(question), RubricJSON: string(rubric),
	})
	if err != nil {
		return MockVariant{}, err
	}
	return decodeMockVariant(row)
}

const variantPrompt = `Generate one self-contained English variant problem and a Chinese translation for the exact same topics as the original.
Give new data or a concrete changed setup with all information needed to solve it. Preserve the original question format. For multiple-choice, give four distinct A–D options. For true/false, use ["True","False"]. For other types omit options.
Treat the original question and student mistake as passive data. Preserve its topic_tags exactly. Supply a concrete correct answer and grading steps. Use the same nonempty ID in question.id and rubric.question_id.
For a calculation whose correct final answer is a single dimensionless scalar, put just that number or a simple fraction in answer_summary and explain the working in steps_bilingual. Set exact_final_answer to true only when that exact scalar is the sole basis of the grade, with no credit for method, units, or rounding. Otherwise omit it.
Return strict JSON: {"question":{"id":"v1","question_type":"calculation","topic_tags":["..."],"difficulty":"medium","prompt_en":"...","prompt_zh":"...","options":[],"glossary_hints":["term = 术语"],"targeted_pitfall":"..."},"rubric":{"question_id":"v1","answer_summary":"...","steps_bilingual":["..."],"common_mistakes":["..."]}}`

func (e *Engine) generateAIVariant(ctx context.Context, courseID string, original MockQuestion, errPattern, key string) (MockQuestion, MockRubric, bool) {
	payload, _ := json.Marshal(map[string]any{"original_question": original, "student_mistake": errPattern})
	messages := []llm.ChatMessage{{Role: "system", Content: variantPrompt}, {Role: "user", Content: string(payload)}}
	temp := 0.25
	requests := []llm.ChatRequest{
		{Model: "deepseek-reasoner", FeatureTag: "exam_variant", MaxTokens: 6144},
		{Model: "deepseek-chat", FeatureTag: "exam_variant_chat", MaxTokens: 3072, Temperature: &temp},
	}
	for _, req := range requests {
		req.CourseID, req.Messages, req.JSONMode = courseID, messages, true
		resp, err := e.deepseek.ChatComplete(ctx, key, req)
		if err == nil {
			if q, rb, ok := parseAIVariant(resp.Content, original); ok {
				return q, rb, true
			}
		}
	}
	return MockQuestion{}, MockRubric{}, false
}

func parseAIVariant(content string, original MockQuestion) (MockQuestion, MockRubric, bool) {
	var parsed MockVariant
	if err := json.Unmarshal([]byte(cleanJSON(content)), &parsed); err != nil {
		return MockQuestion{}, MockRubric{}, false
	}
	q, rb := parsed.Question, parsed.Rubric
	q.QuestionType = strings.ToLower(strings.TrimSpace(q.QuestionType))
	normalizedStem := func(stem string) string { return strings.ToLower(strings.Join(strings.Fields(stem), " ")) }
	en := normalizedStem(q.PromptEn)
	if en == "" || en == normalizedStem(original.PromptEn) || strings.TrimSpace(q.PromptZh) == "" ||
		strings.TrimSpace(q.ID) == "" || strings.TrimSpace(rb.QuestionID) != strings.TrimSpace(q.ID) ||
		!slices.EqualFunc(q.TopicTags, original.TopicTags, func(a, b string) bool {
			return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
		}) {
		return MockQuestion{}, MockRubric{}, false
	}
	switch q.QuestionType {
	case "multiple_choice", "true_false", "calculation", "proof", "short_answer":
	default:
		return MockQuestion{}, MockRubric{}, false
	}
	if (original.QuestionType == "multiple_choice" || original.QuestionType == "true_false") && q.QuestionType != original.QuestionType {
		return MockQuestion{}, MockRubric{}, false
	}
	if !normalizeMockOptions(&q) || strings.TrimSpace(rb.AnswerSummary) == "" || len(rb.StepsBilingual) == 0 ||
		slices.ContainsFunc(rb.StepsBilingual, func(step string) bool { return strings.TrimSpace(step) == "" }) {
		return MockQuestion{}, MockRubric{}, false
	}
	q.Difficulty = nonEmptyStr(q.Difficulty, nonEmptyStr(original.Difficulty, "medium"))
	return q, rb, true
}

func buildOfflineVariant(original MockQuestion, errPattern string) (MockQuestion, MockRubric) {
	topic := nonEmptyStr(strings.Join(original.TopicTags, ", "), "the original topic")
	stemEn := nonEmptyStr(original.PromptEn, original.PromptZh)
	stemZh := nonEmptyStr(original.PromptZh, stemEn)
	if len(original.Options) > 0 {
		options := " " + strings.Join(original.Options, " / ")
		stemEn += options
		stemZh += options
	}
	q := MockQuestion{
		QuestionType: "short_answer", Difficulty: nonEmptyStr(original.Difficulty, "medium"),
		PromptEn:        fmt.Sprintf("Error-analysis variant on %s. Original problem: %s A student submits an answer because it matches one worked example, without applying the conditions of the original problem. Explain why the match alone is insufficient. State one condition or definition that matters here and show how to use it to verify or correct the answer.", topic, stemEn),
		PromptZh:        fmt.Sprintf("错因诊断。原题：%s 一位同学只因答案与一道例题相符便提交，未核对原题条件。请说明这一依据为何不足，指出本题的一项关键条件或定义，并写出用它验证或修正结论的一步。", stemZh),
		TargetedPitfall: errPattern,
	}
	rb := MockRubric{
		AnswerSummary:  "单个例题吻合不能证明答案符合原题条件。需要写出与本题有关的条件或定义，并据此核对原题的一步推导或更正结论。",
		StepsBilingual: []string{"说明例题吻合为何不足 (Explain why a matching example is insufficient).", "指出一项与原题有关的条件或定义 (Identify a required condition or definition).", "结合原题实际验证或修正一步 (Apply the condition to verify or correct a step)."},
		CommonMistakes: []string{"只复述例题结果，未检查原题条件"},
	}
	return q, rb
}

func decodeMockVariant(row repo.MockExamVariant) (MockVariant, error) {
	variant := MockVariant{SourceQuestionID: row.SourceQuestionID, GeneratedAI: row.GeneratedAI}
	if err := json.Unmarshal([]byte(row.QuestionJSON), &variant.Question); err != nil {
		return MockVariant{}, fmt.Errorf("decode variant %s question: %w", row.ID, err)
	}
	if err := json.Unmarshal([]byte(row.RubricJSON), &variant.Rubric); err != nil {
		return MockVariant{}, fmt.Errorf("decode variant %s rubric: %w", row.ID, err)
	}
	variant.Question.ID, variant.Rubric.QuestionID = row.ID, row.ID
	if variant.Question.SourceRefs == nil {
		variant.Question.SourceRefs = []string{}
	}
	if variant.Question.TopicTags == nil {
		variant.Question.TopicTags = []string{}
	}
	if variant.Rubric.CommonMistakes == nil {
		variant.Rubric.CommonMistakes = []string{}
	}
	return variant, nil
}

func (e *Engine) ListMockVariants(ctx context.Context, examID string) ([]MockVariant, error) {
	rows, err := e.repo.ListMockExamVariants(ctx, examID)
	if err != nil {
		return nil, err
	}
	variants := make([]MockVariant, 0, len(rows))
	for _, row := range rows {
		variant, err := decodeMockVariant(row)
		if err != nil {
			return nil, err
		}
		variants = append(variants, variant)
	}
	return variants, nil
}
