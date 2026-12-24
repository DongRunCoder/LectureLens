package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/agent"
	"github.com/dongruncoder/lecture-lens/go-core/internal/contexteng"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/dongruncoder/lecture-lens/go-core/internal/study"
)

type replyStream struct {
	http.ResponseWriter
	ctx          context.Context
	cancel       context.CancelFunc
	vault        *secrets.Vault
	revision     uint64
	feature      string
	raw, visible strings.Builder
}

func (s *Server) stream(feature string, outputTokens int, next http.HandlerFunc) http.HandlerFunc {
	return s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		// HTTP/1 may discard an unread POST body as soon as the first SSE frame
		// is flushed. Buffer only the bounded input, never the model response.
		payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
		if err != nil {
			writeError(w, 400, "invalid_payload", "请求内容过大或无法读取。")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(payload))
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		out := &replyStream{ResponseWriter: w, ctx: ctx, cancel: cancel, vault: s.deps.Vault, revision: s.deps.Vault.ChatRevision(), feature: feature}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("X-Accel-Buffering", "no")
		if out.event("meta", map[string]any{"feature": feature, "context_budget": contexteng.Policy(feature, outputTokens, 0)}) != nil {
			return
		}
		next(out, r.WithContext(llm.WithStream(ctx, feature, out.delta)))
	})
}

func (w *replyStream) event(name string, payload any) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	b, err := json.Marshal(payload)
	if err == nil {
		_, err = fmt.Fprintf(w.ResponseWriter, "event: %s\ndata: %s\n\n", name, b)
	}
	if err == nil {
		err = http.NewResponseController(w.ResponseWriter).Flush()
	}
	if err != nil {
		w.cancel()
	}
	return err
}

func (w *replyStream) delta(d llm.Delta) error {
	if w.vault.ChatRevision() != w.revision {
		return secrets.ErrChatCredentialsChanged
	}
	if d.ReasoningContent != "" {
		if err := w.event("reasoning_delta", map[string]string{"delta": d.ReasoningContent}); err != nil {
			return err
		}
	}
	text := d.Content
	if w.feature == "live_catchup" {
		w.raw.WriteString(text)
		summary := llm.StringField(w.raw.String(), "summary_zh")
		if !strings.HasPrefix(summary, w.visible.String()) {
			return nil
		}
		text = summary[w.visible.Len():]
	}
	if text == "" {
		return nil
	}
	w.visible.WriteString(text)
	return w.event("content_delta", map[string]any{"delta": text, "provisional": true})
}

// Finalize only after the same grounding, credential and transaction checks as
// the v19 JSON handler. The verified result supersedes any rejected draft.
func (w *replyStream) finish(status int, result any) {
	if status >= 400 {
		w.event("error", result)
		return
	}
	if w.vault.ChatRevision() != w.revision {
		w.event("error", map[string]string{"code": "credential_changed"})
		return
	}
	var answer string
	var citations any = []any{}
	var verification any
	switch v := result.(type) {
	case agent.TutorTurnResponse:
		answer, citations, verification = v.ReplyMessage.Content, v.ReplyMessage.Citations, v.ReplyMessage.Verification
	case study.GroundedQAResult:
		answer, citations = v.AnswerZh, v.Citations
		verification = map[string]any{"generated_ai": v.GeneratedAI, "degraded": v.Degraded, "degraded_reason": v.DegradedReason}
	case llm.CatchupResult:
		answer = v.SummaryZh
		verification = v.Fallback
	}
	if answer != w.visible.String() {
		w.event("content_delta", map[string]any{"delta": answer, "replace": w.visible.Len() != 0})
	}
	w.event("citations", map[string]any{"citations": citations})
	w.event("verification", map[string]any{"verification": verification})
	w.event("done", result)
}
