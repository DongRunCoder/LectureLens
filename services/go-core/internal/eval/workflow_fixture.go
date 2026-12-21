package eval

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/exam"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
)

func startWorkflowFixture() (string, func(), error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer "+fixtureKey {
			http.NotFound(w, r)
			return
		}
		var request struct {
			Messages []llm.ChatMessage `json:"messages"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&request) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		reply, ok := workflowFixtureReply(request.Messages)
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		writeWorkflowReply(w, reply)
	})
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 3 * time.Second}
	go func() { _ = server.Serve(listener) }()
	return "http://" + listener.Addr().String(), func() { _ = server.Close() }, nil
}

func writeWorkflowReply(w http.ResponseWriter, reply llm.ChatMessage) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"model": "deepseek-chat", "choices": []map[string]any{{"message": reply}},
	})
}

func workflowFixtureReply(messages []llm.ChatMessage) (llm.ChatMessage, bool) {
	if len(messages) < 2 || messages[0].Role != "system" {
		return llm.ChatMessage{}, false
	}
	system := messages[0].Content
	input := messages[len(messages)-1]
	reply := llm.ChatMessage{Role: "assistant"}
	switch {
	case strings.Contains(system, "Verify each cited claim"):
		var claims []struct {
			ID       int               `json:"id"`
			Text     string            `json:"text"`
			Evidence map[string]string `json:"evidence"`
		}
		if json.Unmarshal([]byte(input.Content), &claims) != nil || len(claims) != 1 ||
			!strings.Contains(claims[0].Text, "局部曲率") || !strings.Contains(claims[0].Evidence[workflowCitation], workflowSlide) {
			return llm.ChatMessage{}, false
		}
		content, _ := json.Marshal(map[string]any{"checks": []map[string]any{{
			"id": claims[0].ID, "supported": true, "quotes": map[string]string{workflowCitation: workflowSlide},
		}}})
		reply.Content = string(content)
	case strings.Contains(system, "ASR transcript proofreader"):
		var request struct {
			SlideText string `json:"slide_text"`
			Segments  []struct {
				ID      string `json:"id"`
				RawText string `json:"raw_text"`
			} `json:"segments"`
		}
		if json.Unmarshal([]byte(input.Content), &request) != nil || !strings.Contains(request.SlideText, workflowSlide) ||
			len(request.Segments) != 1 || request.Segments[0].RawText != workflowRaw || request.Segments[0].ID == "" {
			return llm.ChatMessage{}, false
		}
		content, _ := json.Marshal(map[string]any{
			"repairs": []map[string]any{{"id": request.Segments[0].ID, "repaired_text": workflowCorrected,
				"zh": "海森矩阵描述目标函数的局部曲率。", "confidence": 0.95}},
		})
		reply.Content = string(content)
	case strings.Contains(system, "Agentic Course Tutor"):
		if input.Role == "user" && input.Content == workflowQuestion {
			reply.ToolCalls = []llm.ToolCall{{
				ID: "fixture-search", Type: "function", Function: llm.ToolCallFunction{
					Name: "hybrid_search", Arguments: `{"query":"Hessian matrix","limit":3}`,
				},
			}}
			return reply, true
		}
		var retrieved rag.SearchResult
		if input.Role != "tool" || json.Unmarshal([]byte(input.Content), &retrieved) != nil {
			return llm.ChatMessage{}, false
		}
		for _, hit := range retrieved.Hits {
			if hit.Citation == workflowCitation && strings.Contains(hit.Snippet, workflowSlide) {
				reply.Content = "海森矩阵（Hessian matrix）描述局部曲率 " + hit.Citation + "。"
				return reply, true
			}
		}
		return llm.ChatMessage{}, false
	case strings.Contains(system, "Socratic STEM/CS/Quant Tutor"):
		if input.Content != workflowTutor || !strings.Contains(system, "Level 0/3") ||
			!strings.Contains(messages[1].Content, "course_evidence") || !strings.Contains(messages[1].Content, workflowCitation) {
			return llm.ChatMessage{}, false
		}
		reply.Content = "梯度和海森矩阵中哪个量能帮助你判断局部曲率？"
	case strings.Contains(system, "Generate one self-contained English variant problem"):
		var request struct {
			Original exam.MockQuestion `json:"original_question"`
		}
		if json.Unmarshal([]byte(input.Content), &request) != nil || request.Original.ID != "curvature-constant" {
			return llm.ChatMessage{}, false
		}
		reply.Content = `{"question":{"id":"fixture-variant","question_type":"calculation","topic_tags":["Hessian matrix"],"prompt_en":"Find the 1-by-1 Hessian of g(x)=3x^2/8.","prompt_zh":"求 g(x)=3x²/8 的一维海森矩阵。"},"rubric":{"question_id":"fixture-variant","answer_summary":"0.75","steps_bilingual":["Differentiate twice / 求两次导数。"]}}`
	case strings.Contains(system, "university TA grading"):
		var request struct {
			Question exam.MockQuestion `json:"question"`
			Rubric   exam.MockRubric   `json:"rubric"`
			Answer   string            `json:"student_answer"`
			CodeAct  struct {
				Status string `json:"status"`
			} `json:"codeact_verification"`
		}
		if json.Unmarshal([]byte(input.Content), &request) != nil || request.Question.ID != request.Rubric.QuestionID {
			return llm.ChatMessage{}, false
		}
		wantAnswer, wantRubric := "1/2", "0.5"
		if request.Question.ID != "curvature-constant" {
			if !strings.Contains(request.Question.PromptEn, "3x^2/8") {
				return llm.ChatMessage{}, false
			}
			wantAnswer, wantRubric = "3/4", "0.75"
		}
		if request.Answer != wantAnswer || request.Rubric.AnswerSummary != wantRubric {
			return llm.ChatMessage{}, false
		}
		grade := map[string]any{"score": 95, "outcome": "mastered", "ai_feedback_zh": wantAnswer + " 与评分标准 " + wantRubric + " 相等。"}
		if request.CodeAct.Status != "" {
			grade["codeact_status"] = request.CodeAct.Status
		}
		content, _ := json.Marshal(grade)
		reply.Content = string(content)
	default:
		return llm.ChatMessage{}, false
	}
	return reply, true
}
