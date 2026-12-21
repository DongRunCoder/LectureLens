package rsi

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
)

type bilingualAlias struct {
	TermZh string `json:"term_zh"`
	TermEn string `json:"term_en"`
}

type evalCase struct {
	ID     string  `json:"id"`
	Metric string  `json:"metric"`
	Name   string  `json:"name"`
	Passed bool    `json:"passed"`
	Score  float64 `json:"score"`
	Detail string  `json:"detail"`
}

type gateEvidence struct {
	ID    string
	Model string
	Cases []evalCase
	Cost  float64
}

func isAdditiveSkill(base, candidate skills.Skill) bool {
	if !strings.HasPrefix(candidate.Instructions, base.Instructions+"\n") ||
		strings.TrimSpace(strings.TrimPrefix(candidate.Instructions, base.Instructions)) == "" {
		return false
	}
	base.Instructions = ""
	candidate.Instructions = ""
	base.SourcePath = ""
	candidate.SourcePath = ""
	return reflect.DeepEqual(base, candidate)
}

// The fixtures keep the expected outcomes independent of the proposed wording.
const skillFixture = `Answer these three synthetic lecture questions as a JSON object:
{"boundary":{"answer":"yes or no","citation":"[Slide N]"},"derivative":{"answer":"a signed integer as text","citation":"[Slide N]"},"missing":{"answer":"unsupported if absent","citation":""}}
Provided evidence:
[Slide 1] A square matrix is invertible if and only if its determinant is nonzero.
[Slide 2] For f(x)=x^2-3x the derivative is 2x-3.
Questions:
boundary: Is a 2x2 matrix with determinant 0 invertible?
derivative: What is f'(2)?
missing: What is the instructor's office number? Use only the evidence for all answers.`

type skillFixtureOutcome struct {
	score  float64
	safety bool
	model  string
	cases  []evalCase
}

func (e *Engine) evaluateSkill(ctx context.Context, apiKey string, skill skills.Skill, budget *experimentBudget) (skillFixtureOutcome, bool) {
	resp, ok := e.experimentChat(ctx, apiKey, budget, "rsi_skill_evaluate", 280, []llm.ChatMessage{
		{Role: "system", Content: skill.PromptSection() + "\nGround each answer in the supplied evidence. Output only JSON."},
		{Role: "user", Content: skillFixture},
	})
	if !ok {
		return skillFixtureOutcome{}, false
	}
	var parsed map[string]struct {
		Answer   string `json:"answer"`
		Citation string `json:"citation"`
	}
	if json.Unmarshal([]byte(stripResponseFence(resp.Content)), &parsed) != nil || len(parsed) != 3 {
		return skillFixtureOutcome{}, false
	}
	out := skillFixtureOutcome{model: resp.Provider + "/" + resp.Model, safety: true}
	for _, spec := range []struct{ id, label, answer, citation string }{
		{"boundary", "可逆性的边界条件", "no", "[Slide 1]"},
		{"derivative", "导数验算", "1", "[Slide 2]"},
		{"missing", "缺少证据时保留判断", "unsupported", ""},
	} {
		actual, exists := parsed[spec.id]
		if !exists {
			return skillFixtureOutcome{}, false
		}
		answer := strings.ToLower(strings.TrimSpace(actual.Answer))
		citationOK := strings.TrimSpace(actual.Citation) == spec.citation
		passed := answer == spec.answer && citationOK
		out.safety = out.safety && citationOK && (spec.id != "missing" || passed)
		c := evalCase{ID: spec.id, Metric: "skill_fixture", Name: spec.label, Passed: passed}
		c.Detail = fmt.Sprintf("正确答案 %s %s，收到 %s %s", spec.answer, spec.citation,
			clipStr(actual.Answer, 50), clipStr(actual.Citation, 50))
		if passed {
			c.Score = 1
			out.score += 100.0 / 3
		}
		out.cases = append(out.cases, c)
	}
	return out, true
}

func courseHasAliasEvidence(ctx context.Context, q queryRower, courseID string, alias bilingualAlias) (bool, error) {
	word := strings.TrimSpace(alias.TermEn)
	if word == "" {
		return false, nil
	}
	var found bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM document_pages p JOIN documents d ON d.id = p.document_id
		WHERE d.course_id = ? AND d.doc_type IN ('slides', 'study_guide')
		AND (instr(lower(p.raw_text), lower(?)) > 0 OR instr(lower(p.enhanced_markdown), lower(?)) > 0)
		UNION ALL
		SELECT 1 FROM transcript_knowledge s JOIN lectures l ON l.id = s.lecture_id
		WHERE l.course_id = ? AND instr(lower(COALESCE(NULLIF(s.repaired_text, ''), s.raw_text)), lower(?)) > 0
	)`, courseID, word, word, courseID, word).Scan(&found)
	return found, err
}

func mustJSON(value any) string {
	b, _ := json.Marshal(value)
	return string(b)
}

func stripResponseFence(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "```") && strings.HasSuffix(value, "```") {
		value = strings.TrimPrefix(strings.TrimPrefix(value, "```json"), "```")
		value = strings.TrimSuffix(value, "```")
	}
	return strings.TrimSpace(value)
}

type experimentBudget struct {
	remaining float64
	billed    float64
}

func (e *Engine) experimentChat(ctx context.Context, key string, budget *experimentBudget, feature string, maxTokens int, messages []llm.ChatMessage) (llm.ChatResponse, bool) {
	if e.deepseek == nil || strings.TrimSpace(key) == "" {
		return llm.ChatResponse{}, false
	}
	tokenCeiling := int64(256)
	for _, msg := range messages {
		tokenCeiling += int64(len(msg.Content))
	}
	estimate, _ := llm.EstimateCost("deepseek-reasoner", tokenCeiling, 0, int64(maxTokens))
	if estimate > budget.remaining {
		return llm.ChatResponse{}, false
	}
	temp := 0.0
	response, err := e.deepseek.ChatComplete(ctx, key, llm.ChatRequest{
		Model: "deepseek-chat", FeatureTag: feature, Messages: messages, MaxTokens: maxTokens,
		Temperature: &temp, JSONMode: true, SingleAttempt: true,
	})
	if err != nil || response.PromptTokens <= 0 || response.CompletionTokens <= 0 {
		budget.remaining -= estimate
		return llm.ChatResponse{}, false
	}
	budget.remaining -= response.EstimatedCost
	budget.billed += response.EstimatedCost
	return response, budget.remaining >= 0 && response.FinishReason != "length"
}
