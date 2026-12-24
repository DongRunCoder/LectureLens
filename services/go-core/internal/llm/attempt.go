package llm

import (
	"context"
	"errors"
	"net/http/httptrace"
	"strings"
	"time"
)

const liveTranslationTimeout = 8 * time.Second

type chatBudget struct{ firstByte, firstDelta, total time.Duration }

// The overall deadline is shared by the chain. A standby route must not
// shorten an active request or get a fresh deadline after a slow response.
func budgetFor(in ChatRequest) chatBudget {
	switch {
	case in.FeatureTag == "live_translate":
		return chatBudget{4 * time.Second, 6 * time.Second, liveTranslationTimeout}
	case in.SingleAttempt:
		return chatBudget{25 * time.Second, 28 * time.Second, 30 * time.Second}
	case in.Model == "deepseek-reasoner" || strings.HasPrefix(in.FeatureTag, "exam_"):
		return chatBudget{90 * time.Second, 105 * time.Second, 115 * time.Second}
	default:
		return chatBudget{45 * time.Second, 60 * time.Second, 115 * time.Second}
	}
}

var (
	errFirstByte  = errors.New("first byte timeout")
	errFirstDelta = errors.New("first content timeout")
)

func beginAttempt(ctx context.Context, in *ChatRequest) (context.Context, func(), func()) {
	budget := budgetFor(*in)
	attempt, cancel := context.WithCancelCause(ctx)
	first := time.AfterFunc(budget.firstByte, func() { cancel(errFirstByte) })
	received := func() { first.Stop() }
	attempt = httptrace.WithClientTrace(attempt, &httptrace.ClientTrace{GotFirstResponseByte: received})
	var delta *time.Timer
	if emit := in.emit; emit != nil {
		delta = time.AfterFunc(budget.firstDelta, func() { cancel(errFirstDelta) })
		in.emit = func(d Delta) error {
			delta.Stop()
			if err := attempt.Err(); err != nil {
				return err
			}
			return emit(d)
		}
	}
	return attempt, received, func() {
		received()
		if delta != nil {
			delta.Stop()
		}
		cancel(nil)
	}
}

func timeoutCode(ctx context.Context) string {
	switch context.Cause(ctx) {
	case errFirstByte:
		return "first_byte_timeout"
	case errFirstDelta:
		return "first_content_timeout"
	case context.DeadlineExceeded:
		return "timeout"
	}
	return ""
}
