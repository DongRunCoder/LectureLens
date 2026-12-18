package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
)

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
		"timeout_sec": 5.0,
	}, &out)
	if err != nil {
		return SandboxResult{Passed: false, ErrorCode: "worker_error", Stderr: err.Error()}, err
	}
	return out, nil
}

type VerifierAgent struct {
	repo     *repo.Repository
	deepseek *llm.DeepSeekClient
	skills   *skills.Registry
	tracer   *trace.Tracer
	sandbox  SandboxRunner
}

func NewVerifierAgent(r *repo.Repository, ds *llm.DeepSeekClient, sk *skills.Registry, tr *trace.Tracer, sb SandboxRunner) *VerifierAgent {
	return &VerifierAgent{repo: r, deepseek: ds, skills: sk, tracer: tr, sandbox: sb}
}

type QuestionVerifyRequest struct {
	CourseID        string `json:"course_id"`
	Prompt          string `json:"prompt"`
	ReferenceAnswer string `json:"reference_answer"`
	VerifyPython    string `json:"verify_python"`
	DeepSeekKey     string `json:"-"`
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

// VerifyQuestionWithCodeAct runs a Generator <-> Sandbox Verifier refinement loop (up to 2 automatic repairs).
func (v *VerifierAgent) VerifyQuestionWithCodeAct(ctx context.Context, req QuestionVerifyRequest) (QuestionVerifyReport, error) {
	skillID := "general-academic"
	if req.CourseID != "" && v.repo != nil {
		if c, err := v.repo.GetCourse(ctx, req.CourseID); err == nil && c.SkillID != "" {
			skillID = c.SkillID
		}
	}
	var ar *trace.ActiveRun
	if v.tracer != nil {
		ar = v.tracer.StartRun(ctx, "codeact_verifier", req.CourseID, skillID, req.Prompt)
	}

	code := strings.TrimSpace(req.VerifyPython)
	refAns := strings.TrimSpace(req.ReferenceAnswer)
	if code == "" && strings.TrimSpace(req.DeepSeekKey) != "" && v.deepseek != nil {
		code = v.draftVerificationScript(ctx, ar, req.CourseID, skillID, req.Prompt, refAns, req.DeepSeekKey)
	}
	if code == "" || v.sandbox == nil {
		runID := ""
		if ar != nil {
			ar.Finish(ctx, "skipped", "sandbox or script unavailable")
			runID = ar.ID()
		}
		return QuestionVerifyReport{
			Verified:    false,
			FinalAnswer: refAns,
			FinalCode:   code,
			Sandbox:     SandboxResult{Passed: false, ErrorCode: "sandbox_unavailable"},
			TraceRunID:  runID,
		}, nil
	}

	var lastRes SandboxResult
	retries := 0
	refined := false
	for attempt := 0; attempt < 3; attempt++ {
		sp := ar.StartSpan("sandbox", fmt.Sprintf("codeact_exec_%d", attempt+1), "", map[string]string{"code": code})
		res, err := v.sandbox.ExecutePython(ctx, code)
		if err != nil {
			res.Passed = false
			if res.Stderr == "" {
				res.Stderr = err.Error()
			}
		}
		lastRes = res
		spStatus := "failed"
		if res.Passed {
			spStatus = "ok"
		}
		sp.End(ctx, spStatus, res, 0)
		if res.Passed {
			break
		}
		if attempt == 2 || strings.TrimSpace(req.DeepSeekKey) == "" || v.deepseek == nil {
			break
		}
		// Feed exact sandbox failure back to Generator/Critic to self-correct answer & verification script.
		retries++
		newAns, newCode, ok := v.refineFromSandboxFailure(ctx, ar, req.CourseID, skillID, req.Prompt, refAns, code, res, req.DeepSeekKey)
		if !ok {
			break
		}
		refAns = newAns
		code = newCode
		refined = true
	}

	status := "failed"
	if lastRes.Passed {
		status = "ok"
	}
	runID := ""
	if ar != nil {
		ar.Finish(ctx, status, fmt.Sprintf("verified=%t retries=%d", lastRes.Passed, retries))
		runID = ar.ID()
	}
	return QuestionVerifyReport{
		Verified:        lastRes.Passed,
		Retries:         retries,
		FinalAnswer:     refAns,
		FinalCode:       code,
		Sandbox:         lastRes,
		RefinedByCritic: refined,
		TraceRunID:      runID,
	}, nil
}

func (v *VerifierAgent) draftVerificationScript(ctx context.Context, ar *trace.ActiveRun, courseID, skillID, prompt, refAns, apiKey string) string {
	sp := ar.StartSpan("llm", "draft_verify_script", "", map[string]string{"prompt": prompt})
	temp := 0.1
	resp, err := v.deepseek.ChatComplete(ctx, apiKey, llm.ChatRequest{
		Model: "deepseek-chat", FeatureTag: "codeact_draft", CourseID: courseID,
		Temperature: &temp, MaxTokens: 1600, JSONMode: true,
		Messages: []llm.ChatMessage{
			{
				Role: "system",
				Content: `Write a short pure-Python verification script (using only math, fractions, statistics, sympy, numpy) that asserts the reference answer to a STEM/CS/Quant question is mathematically/algorithmically correct and prints the verified result.
Return strict JSON: {"verify_python":"..."}`,
			},
			{Role: "user", Content: fmt.Sprintf("Question: %s\nReference Answer: %s", prompt, refAns)},
		},
	})
	if err != nil {
		sp.End(ctx, "error", map[string]string{"error": err.Error()}, 0)
		return ""
	}
	ar.AddUsage(resp.PromptTokens+resp.CompletionTokens, resp.CacheHitTokens, resp.EstimatedCost)
	var parsed struct {
		VerifyPython string `json:"verify_python"`
	}
	_ = json.Unmarshal([]byte(stripAgentFence(resp.Content)), &parsed)
	sp.End(ctx, "ok", map[string]int{"code_len": len(parsed.VerifyPython)}, resp.PromptTokens+resp.CompletionTokens)
	return strings.TrimSpace(parsed.VerifyPython)
}

func (v *VerifierAgent) refineFromSandboxFailure(
	ctx context.Context,
	ar *trace.ActiveRun,
	courseID, skillID, prompt, refAns, failedCode string,
	sbRes SandboxResult,
	apiKey string,
) (string, string, bool) {
	sp := ar.StartSpan("llm", "critic_refine_after_sandbox_fail", "", map[string]any{"stderr": sbRes.Stderr, "error_code": sbRes.ErrorCode})
	temp := 0.1
	skillPrompt := ""
	if v.skills != nil {
		skillPrompt = v.skills.BuildPromptSection(skillID)
	}
	payload, _ := json.Marshal(map[string]any{
		"question":         prompt,
		"reference_answer": refAns,
		"failed_code":      failedCode,
		"sandbox_stdout":   sbRes.Stdout,
		"sandbox_stderr":   sbRes.Stderr,
		"error_code":       sbRes.ErrorCode,
	})
	resp, err := v.deepseek.ChatComplete(ctx, apiKey, llm.ChatRequest{
		Model: "deepseek-chat", FeatureTag: "codeact_refine", CourseID: courseID,
		Temperature: &temp, MaxTokens: 2000, JSONMode: true,
		Messages: []llm.ChatMessage{
			{
				Role: "system",
				Content: skillPrompt + `
The Python sandbox verification FAILED for the proposed STEM/CS/Quant answer.
Inspect the exact stderr/assertion failure, correct any mathematical or coding error in BOTH reference_answer and verify_python (using only math/sympy/numpy/statistics/fractions).
Return strict JSON: {"reference_answer":"...","verify_python":"..."}`,
			},
			{Role: "user", Content: string(payload)},
		},
	})
	if err != nil {
		sp.End(ctx, "error", map[string]string{"error": err.Error()}, 0)
		return refAns, failedCode, false
	}
	ar.AddUsage(resp.PromptTokens+resp.CompletionTokens, resp.CacheHitTokens, resp.EstimatedCost)
	var parsed struct {
		ReferenceAnswer string `json:"reference_answer"`
		VerifyPython    string `json:"verify_python"`
	}
	if json.Unmarshal([]byte(stripAgentFence(resp.Content)), &parsed) != nil || strings.TrimSpace(parsed.VerifyPython) == "" {
		sp.End(ctx, "error", map[string]string{"error": "invalid_json"}, resp.PromptTokens+resp.CompletionTokens)
		return refAns, failedCode, false
	}
	sp.End(ctx, "ok", map[string]bool{"refined": true}, resp.PromptTokens+resp.CompletionTokens)
	ans := strings.TrimSpace(parsed.ReferenceAnswer)
	if ans == "" {
		ans = refAns
	}
	return ans, strings.TrimSpace(parsed.VerifyPython), true
}

type StudentVerifyRequest struct {
	CourseID       string `json:"course_id"`
	Question       string `json:"question"`
	ExpectedExpr   string `json:"expected_expr"`
	StudentExpr    string `json:"student_expr"`
	Tolerance      float64 `json:"tolerance"`
	DeepSeekKey    string `json:"-"`
}

type StudentVerifyResult struct {
	Equivalent    bool          `json:"equivalent"`
	Method        string        `json:"method"` // sympy_symbolic | numeric_tol | unavailable
	DiagnosticZh  string        `json:"diagnostic_zh"`
	Sandbox       SandboxResult `json:"sandbox"`
	TraceRunID    string        `json:"trace_run_id"`
}

// VerifyStudentQuantitativeAnswer checks symbolic/numerical equivalence of student STEM/Quant answers inside Python sandbox.
func (v *VerifierAgent) VerifyStudentQuantitativeAnswer(ctx context.Context, req StudentVerifyRequest) (StudentVerifyResult, error) {
	exp := strings.TrimSpace(req.ExpectedExpr)
	stu := strings.TrimSpace(req.StudentExpr)
	if exp == "" || stu == "" {
		return StudentVerifyResult{}, repo.ErrInvalidInput
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-4
	}
	var ar *trace.ActiveRun
	if v.tracer != nil {
		ar = v.tracer.StartRun(ctx, "codeact_verifier", req.CourseID, "", "verify_student_expr: "+stu)
	}
	if v.sandbox == nil {
		runID := ""
		if ar != nil {
			ar.Finish(ctx, "skipped", "sandbox unavailable")
			runID = ar.ID()
		}
		return StudentVerifyResult{
			Equivalent:   strings.EqualFold(exp, stu),
			Method:       "unavailable",
			DiagnosticZh: "Python 验算沙盒未启动，已回退为文本比对。",
			TraceRunID:   runID,
		}, nil
	}

	// Safely embed expressions as JSON string literals so untrusted input can NEVER break out of Python string syntax.
	expJSON, _ := json.Marshal(exp)
	stuJSON, _ := json.Marshal(stu)
	code := fmt.Sprintf(`import json, math
expected_raw = json.loads(%q)
student_raw = json.loads(%q)
tol = %g
try:
    import sympy as sp
    e1 = sp.sympify(expected_raw)
    e2 = sp.sympify(student_raw)
    diff = sp.simplify(e1 - e2)
    if diff == 0:
        print(json.dumps({"equivalent": True, "method": "sympy_symbolic", "detail": "符号化简完全等价"}))
    else:
        num = abs(complex(diff.evalf()))
        ok = num <= tol
        print(json.dumps({"equivalent": ok, "method": "numeric_tol", "detail": f"数值差值={num:.6g}, 容差={tol}"}))
except Exception:
    v1 = float(expected_raw)
    v2 = float(student_raw)
    ok = abs(v1 - v2) <= tol
    print(json.dumps({"equivalent": ok, "method": "numeric_tol", "detail": f"数值比对 |{v1} - {v2}| = {abs(v1-v2):.6g}"}))
`, string(expJSON), string(stuJSON), tol)

	sp := ar.StartSpan("sandbox", "sympy_equivalence_check", "", map[string]string{"expected": exp, "student": stu})
	sbRes, err := v.sandbox.ExecutePython(ctx, code)
	if err != nil {
		sp.End(ctx, "error", map[string]string{"error": err.Error()}, 0)
	} else {
		sp.End(ctx, "ok", sbRes, 0)
	}

	out := StudentVerifyResult{Sandbox: sbRes, Method: "numeric_tol"}
	if sbRes.Passed {
		var parsed struct {
			Equivalent bool   `json:"equivalent"`
			Method     string `json:"method"`
			Detail     string `json:"detail"`
		}
		if json.Unmarshal([]byte(sbRes.Stdout), &parsed) == nil {
			out.Equivalent = parsed.Equivalent
			out.Method = parsed.Method
			if parsed.Equivalent {
				out.DiagnosticZh = "✅ Python 沙盒验算通过：" + parsed.Detail
			} else {
				out.DiagnosticZh = "❌ Python 沙盒检测到结果不等价：" + parsed.Detail
			}
		}
	} else {
		out.DiagnosticZh = "⚠️ 无法将表达式解析为标准数学/数值形式：" + sbRes.Stderr
	}
	if ar != nil {
		ar.Finish(ctx, "ok", out.DiagnosticZh)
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
