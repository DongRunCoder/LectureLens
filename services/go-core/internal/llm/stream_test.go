package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestChatStreamFramingUsageAndCancellation(t *testing.T) {
	for _, abort := range []bool{false, true} {
		stopped := make(chan struct{})
		u := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer close(stopped)
			if r.Header.Get("Accept") != "text/event-stream" {
				t.Error("missing Accept")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, ": ping\r\n\r\ndata: "+`{"choices":[{"delta":{"reasoning_content":"think"}}]}`+"\r\n\r\n")
			w.(http.Flusher).Flush()
			if abort {
				select {
				case <-r.Context().Done():
				case <-time.After(2 * time.Second):
					t.Error("upstream not canceled")
				}
				return
			}
			fmt.Fprint(w, "data: "+`{"choices":[{"delta":{"content":"内容"},"finish_reason":"stop"}]}`+"\n\ndata: "+`{"choices":[],"usage":{"completion_tokens":7}}`+"\n\ndata: [DONE]\n\n")
		}))
		c := NewDeepSeekClient(u.URL, nil)
		ctx, cancel := context.WithCancel(t.Context())
		var got strings.Builder
		res, err := c.ChatStream(ctx, ChatRequest{APIKey: "fixture"}, func(d Delta) error {
			got.WriteString(d.ReasoningContent + d.Content)
			if abort {
				cancel()
			}
			return nil
		})
		cancel()
		u.Close()
		<-stopped
		if abort && err == nil || !abort && (err != nil || got.String() != "think内容" || res.CompletionTokens != 7 || res.Content != "内容" || res.ReasoningContent != "think") {
			t.Fatalf("abort=%t %+v %v", abort, res, err)
		}
	}
}
