package llm

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
)

type Delta struct {
	Content          string `json:"content"`
	ReasoningContent string `json:"reasoning_content"`
}
type DeltaHandler func(Delta) error
type streamKey struct{}
type streamBinding struct {
	feature string
	emit    DeltaHandler
}

// Scope the callback to the draft only. Grounding judges and verification calls
// in the same request must not leak their own messages into the reply.
func WithStream(ctx context.Context, feature string, emit DeltaHandler) context.Context {
	return context.WithValue(ctx, streamKey{}, streamBinding{feature, emit})
}

func (c *DeepSeekClient) ChatStream(ctx context.Context, in ChatRequest, onDelta DeltaHandler) (ChatResponse, error) {
	in.emit = onDelta
	return c.chat(ctx, in.APIKey, in)
}

type completionChoice struct {
	FinishReason string `json:"finish_reason"`
	Delta        Delta  `json:"delta"`
	Message      struct {
		Delta
		ToolCalls []ToolCall `json:"tool_calls"`
	} `json:"message"`
}
type completion struct {
	Model   string             `json:"model"`
	Choices []completionChoice `json:"choices"`
	Error   json.RawMessage    `json:"error"`
	Usage   *completionUsage   `json:"usage"`
}
type completionUsage struct {
	PromptTokens         int64 `json:"prompt_tokens"`
	PromptCacheHitTokens int64 `json:"prompt_cache_hit_tokens"`
	CompletionTokens     int64 `json:"completion_tokens"`
	PromptTokensDetails  struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

var invalidStream = &ProviderError{Code: "invalid_stream", Message: "模型流式响应无效或提前中断。", Status: 502}

func readStream(ctx context.Context, body io.Reader, native bool, emit DeltaHandler) (completion, error) {
	scanner := bufio.NewScanner(io.LimitReader(body, 8<<20))
	scanner.Buffer(make([]byte, 4096), 1<<20)
	out := completion{Choices: make([]completionChoice, 1)}
	var text, thought strings.Builder
	done := false
	consume := func(data string) error {
		if data == "[DONE]" {
			done = true
			return nil
		}
		var d Delta
		if native {
			var packet nativeResponse
			if json.Unmarshal([]byte(data), &packet) != nil || packet.Error != "" {
				return invalidStream
			}
			d = Delta{packet.Message.Content, packet.Message.Thinking}
			if packet.Done {
				done = true
				out.Choices[0].FinishReason = "stop"
				out.Usage = &completionUsage{PromptTokens: packet.Prompt, CompletionTokens: packet.Completion}
			}
		} else {
			var packet completion
			if json.Unmarshal([]byte(data), &packet) != nil || len(packet.Error) > 0 && string(packet.Error) != "null" {
				return invalidStream
			}
			if packet.Model != "" {
				out.Model = packet.Model
			}
			if packet.Usage != nil {
				out.Usage = packet.Usage
			}
			if len(packet.Choices) == 0 {
				return nil
			}
			choice := packet.Choices[0]
			d = choice.Delta
			if choice.FinishReason != "" {
				out.Choices[0].FinishReason = choice.FinishReason
			}
		}
		if d == (Delta{}) {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := emit(d); err != nil {
			return err
		}
		text.WriteString(d.Content)
		thought.WriteString(d.ReasoningContent)
		return nil
	}
	var fields []string
	for !done && scanner.Scan() {
		line := scanner.Text()
		if native {
			if err := consume(line); err != nil {
				return completion{}, err
			}
		} else if strings.HasPrefix(line, "data:") {
			fields = append(fields, strings.TrimSpace(line[5:]))
		} else if line == "" && len(fields) > 0 {
			if err := consume(strings.Join(fields, "\n")); err != nil {
				return completion{}, err
			}
			fields = nil
		}
	}
	if err := ctx.Err(); err != nil {
		return completion{}, err
	}
	if scanner.Err() != nil {
		return completion{}, invalidStream
	}
	if len(fields) > 0 {
		if err := consume(strings.Join(fields, "\n")); err != nil {
			return completion{}, err
		}
	}
	if (!done && out.Choices[0].FinishReason == "") || text.Len() == 0 {
		return completion{}, invalidStream
	}
	out.Choices[0].Message.Delta = Delta{text.String(), thought.String()}
	return out, nil
}
