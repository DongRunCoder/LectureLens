package agent

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

const SandboxExecutionTimeout = 5 * time.Second

type WorkerJSONPoster interface {
	PostJSON(ctx context.Context, path string, payload any, out any) error
}

type WorkerSandbox struct {
	poster WorkerJSONPoster
}

func NewWorkerSandbox(poster WorkerJSONPoster) *WorkerSandbox {
	if poster == nil {
		return nil
	}
	return &WorkerSandbox{poster: poster}
}

func (w *WorkerSandbox) ExecutePython(ctx context.Context, code string) (SandboxResult, error) {
	if w == nil || w.poster == nil {
		return SandboxResult{Passed: false, ErrorCode: "worker_unavailable", Stderr: "Python Worker 沙盒未就绪。"}, nil
	}
	var out SandboxResult
	err := w.poster.PostJSON(ctx, "/v1/sandbox/exec", map[string]any{
		"code":        code,
		"timeout_sec": SandboxExecutionTimeout.Seconds(),
	}, &out)
	if err != nil {
		return SandboxResult{Passed: false, ErrorCode: "worker_error", Stderr: err.Error()}, err
	}
	return out, nil
}

type VerifierAgent struct {
	repo     *repo.Repository
	deepseek *llm.DeepSeekClient
	tracer   *trace.Tracer
	sandbox  SandboxRunner
}

func NewVerifierAgent(r *repo.Repository, ds *llm.DeepSeekClient, tr *trace.Tracer, sb SandboxRunner) *VerifierAgent {
	return &VerifierAgent{repo: r, deepseek: ds, tracer: tr, sandbox: sb}
}

type QuestionVerifyRequest struct {
	CourseID        string `json:"course_id"`
	Prompt          string `json:"prompt"`
	ReferenceAnswer string `json:"reference_answer"`
	VerifyPython    string `json:"verify_python"` // Legacy input. Verification uses the parsed question.
}

type QuestionVerifyReport struct {
	Verified        bool          `json:"verified"`
	Retries         int           `json:"retries"`
	FinalAnswer     string        `json:"final_answer"`
	FinalCode       string        `json:"final_code"`
	Sandbox         SandboxResult `json:"sandbox"`
	RefinedByCritic bool          `json:"refined_by_critic"`
	TraceRunID      string        `json:"trace_run_id"`
}

// VerifyQuestionWithCodeAct compares the supplied answer against a local calculation
// derived from the question. A caller-supplied script cannot establish correctness.
func (v *VerifierAgent) VerifyQuestionWithCodeAct(ctx context.Context, req QuestionVerifyRequest) (QuestionVerifyReport, error) {
	skillID := "general-academic"
	if req.CourseID != "" && v.repo != nil {
		course, err := v.repo.GetCourse(ctx, req.CourseID)
		if err != nil {
			return QuestionVerifyReport{}, err
		}
		skillID = course.SkillID
	}
	report := QuestionVerifyReport{FinalAnswer: strings.TrimSpace(req.ReferenceAnswer)}
	calculation, ok := parseCalculationQuestion(req.Prompt)
	reference, valid := parseMathTerm(req.ReferenceAnswer)
	if !ok || !valid {
		report.Sandbox.ErrorCode = "unsupported_calculation"
		return report, nil
	}
	var ar *trace.ActiveRun
	if v.tracer != nil {
		ar = v.tracer.StartRun(ctx, "codeact_verifier", req.CourseID, skillID, req.Prompt)
		ctx = ar.Context(ctx)
	}
	sp := ar.StartSpan("sandbox", "independent_calculation", "", nil)
	result, matched, checked := compareMathWithWorker(ctx, v.sandbox, calculation, reference, 0)
	report.Sandbox, report.Verified = result, matched
	status := "unavailable"
	if checked {
		status = "mismatched"
		if matched {
			status = "ok"
		}
	}
	sp.End(ctx, status, result, 0)
	if ar != nil {
		ar.Finish(ctx, status, "独立计算参考答案")
		report.TraceRunID = ar.ID()
	}
	return report, nil
}

type StudentVerifyRequest struct {
	CourseID     string  `json:"course_id"`
	Question     string  `json:"question"`
	ExpectedExpr string  `json:"expected_expr"`
	StudentExpr  string  `json:"student_expr"`
	Tolerance    float64 `json:"tolerance"`
	DeepSeekKey  string  `json:"-"`
}

type StudentVerifyResult struct {
	Equivalent   bool          `json:"equivalent"`
	Method       string        `json:"method"` // sympy_symbolic | numeric_tol | unavailable
	DiagnosticZh string        `json:"diagnostic_zh"`
	Sandbox      SandboxResult `json:"sandbox"`
	TraceRunID   string        `json:"trace_run_id"`
}

// VerifyStudentQuantitativeAnswer compares supported expressions in the local Python Worker.
func (v *VerifierAgent) VerifyStudentQuantitativeAnswer(ctx context.Context, req StudentVerifyRequest) (StudentVerifyResult, error) {
	exp := strings.TrimSpace(req.ExpectedExpr)
	stu := strings.TrimSpace(req.StudentExpr)
	if exp == "" || stu == "" {
		return StudentVerifyResult{}, repo.ErrInvalidInput
	}
	out := StudentVerifyResult{Method: "unavailable"}
	expected, expectedOK := parseMathTerm(exp)
	student, studentOK := parseMathTerm(stu)
	if !expectedOK || !studentOK {
		out.DiagnosticZh = "当前只能核对纯数值或单变量多项式；涉及定义域的表达式暂未验算。"
		out.Sandbox.ErrorCode = "unsupported_expression"
		return out, nil
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-4
	}
	var ar *trace.ActiveRun
	if v.tracer != nil {
		ar = v.tracer.StartRun(ctx, "codeact_verifier", req.CourseID, "", "verify_student_expr: "+stu)
		ctx = ar.Context(ctx)
	}
	sp := ar.StartSpan("sandbox", "sympy_equivalence_check", "", map[string]string{"expected": exp, "student": stu})
	result, matched, checked := compareMathWithWorker(ctx, v.sandbox, trustedCalculation{term: student}, expected, tol)
	out.Sandbox = result
	status := "unavailable"
	switch {
	case !checked:
		out.DiagnosticZh = "当前未能完成表达式验算。"
	case matched:
		status = "ok"
		out.Equivalent = true
		out.Method = "sympy_symbolic"
		out.DiagnosticZh = "两条输入表达式等价，或数值在允许的误差内。此结果仅比较输入表达式。"
	default:
		status = "mismatched"
		out.Method = "sympy_symbolic"
		out.DiagnosticZh = "两条输入表达式不等价，或数值差异超出允许的误差。"
	}
	if checked && !student.variable && !expected.variable {
		out.Method = "numeric_tol"
	}
	sp.End(ctx, status, result, 0)
	if ar != nil {
		ar.Finish(ctx, status, out.DiagnosticZh)
		out.TraceRunID = ar.ID()
	}
	return out, nil
}

type DiffCriticReport struct {
	SegmentID         string  `json:"segment_id"`
	RecommendedChoice string  `json:"recommended_choice"` // accept_repair | keep_raw | hybrid
	Confidence        float64 `json:"confidence"`
	SuggestedText     string  `json:"suggested_text"`
	RationaleZh       string  `json:"rationale_zh"`
	GeneratedAI       bool    `json:"generated_ai"`
	TraceRunID        string  `json:"trace_run_id"`
}

// CritiqueDiffGuardRepair runs an independent Critic Agent over a flagged PPT repair segment.
func (v *VerifierAgent) CritiqueDiffGuardRepair(ctx context.Context, courseID, lectureID, segmentID, deepseekKey string) (DiffCriticReport, error) {
	segs, err := v.repo.ListTranscriptSegments(ctx, lectureID)
	if err != nil {
		return DiffCriticReport{}, err
	}
	var target *repo.TranscriptSegment
	var prevText, nextText string
	for i := range segs {
		if segs[i].ID == segmentID {
			target = &segs[i]
			if i > 0 {
				prevText = segs[i-1].RawText
			}
			if i+1 < len(segs) {
				nextText = segs[i+1].RawText
			}
			break
		}
	}
	if target == nil {
		return DiffCriticReport{}, repo.ErrNotFound
	}

	var ar *trace.ActiveRun
	if v.tracer != nil {
		ar = v.tracer.StartRun(ctx, "repair_critic", courseID, "", target.RawText)
		ctx = ar.Context(ctx)
	}

	var slideText string
	if target.SlidePageID != "" {
		docs, _ := v.repo.ListDocuments(ctx, courseID, lectureID, "slides")
		for _, d := range docs {
			pages, _ := v.repo.ListDocumentPages(ctx, d.ID)
			for _, pg := range pages {
				if pg.ID == target.SlidePageID {
					slideText = pg.RawText
					break
				}
			}
		}
	}

	report := DiffCriticReport{
		SegmentID:         segmentID,
		RecommendedChoice: "keep_raw",
		Confidence:        target.RepairConfidence,
		SuggestedText:     target.RawText,
		RationaleZh:       "当前修复改动较大或置信度偏低，建议先对照原声回听，保留原转写以防幻觉改写。",
	}

	if strings.TrimSpace(deepseekKey) != "" && v.deepseek != nil {
		sp := ar.StartSpan("llm", "diff_guard_critic", "", map[string]any{"raw": target.RawText, "repaired": target.RepairedText})
		payload, _ := json.Marshal(map[string]any{
			"prev_context":      prevText,
			"raw_asr_text":      target.RawText,
			"proposed_repair":   target.RepairedText,
			"next_context":      nextText,
			"aligned_slide":     slideText,
			"repair_confidence": target.RepairConfidence,
		})
		temp := 0.1
		resp, err := v.deepseek.ChatComplete(ctx, deepseekKey, llm.ChatRequest{
			Model: "deepseek-chat", FeatureTag: "diff_guard_critic", CourseID: courseID, LectureID: lectureID,
			Temperature: &temp, MaxTokens: 450, JSONMode: true,
			Messages: []llm.ChatMessage{
				{
					Role: "system",
					Content: `You are an independent Diff-Guard Critic auditing an ASR transcript repair against the professor's slide.
Decide whether proposed_repair accurately fixes a phonetic ASR error (accept_repair), hallucinates/over-rewrites (keep_raw), or needs a minimal phonetic fix (hybrid).
Return strict JSON: {"recommended_choice":"accept_repair|keep_raw|hybrid","confidence":0.0,"suggested_text":"...","rationale_zh":"1-2 sentences in Chinese"}`,
				},
				{Role: "user", Content: string(payload)},
			},
		})
		if err == nil {
			ar.AddUsage(resp.PromptTokens+resp.CompletionTokens, resp.CacheHitTokens, resp.EstimatedCost)
			var parsed struct {
				RecommendedChoice string  `json:"recommended_choice"`
				Confidence        float64 `json:"confidence"`
				SuggestedText     string  `json:"suggested_text"`
				RationaleZh       string  `json:"rationale_zh"`
			}
			if json.Unmarshal([]byte(stripAgentFence(resp.Content)), &parsed) == nil && parsed.RationaleZh != "" {
				report.RecommendedChoice = parsed.RecommendedChoice
				report.Confidence = parsed.Confidence
				if strings.TrimSpace(parsed.SuggestedText) != "" {
					report.SuggestedText = strings.TrimSpace(parsed.SuggestedText)
				}
				report.RationaleZh = strings.TrimSpace(parsed.RationaleZh)
				report.GeneratedAI = true
				sp.End(ctx, "ok", parsed, resp.PromptTokens+resp.CompletionTokens)
			} else {
				sp.End(ctx, "error", map[string]string{"error": "parse_failed"}, resp.PromptTokens+resp.CompletionTokens)
			}
		} else {
			sp.End(ctx, "error", map[string]string{"error": err.Error()}, 0)
		}
	} else if target.RepairedText != "" && target.RepairConfidence >= 0.72 {
		report.RecommendedChoice = "accept_repair"
		report.SuggestedText = target.RepairedText
		report.RationaleZh = "修复置信度高于安全阈值且与课件术语一致，推荐采纳精修文本。"
	}

	if ar != nil {
		ar.Finish(ctx, "ok", report.RecommendedChoice)
		report.TraceRunID = ar.ID()
	}
	return report, nil
}

func stripAgentFence(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}
