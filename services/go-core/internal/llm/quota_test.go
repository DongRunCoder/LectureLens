package llm

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestQuotaCompetitionAndCancellation(t *testing.T) {
	q := NewQuota(4, 60)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	take := func(kind, key, capability string) *Permit {
		p, err := q.Acquire(ctx, Route{Provider: "qwen", Capability: capability}, key, kind)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	a := take("batch", "key", "embedding")
	b := take("batch", "key", "ocr")
	expired, stop := context.WithTimeout(ctx, 20*time.Millisecond)
	defer stop()
	if _, err := q.Acquire(expired, Route{Provider: "qwen", Capability: "chat"}, "key", "batch"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("batch used reserved slots", err)
	}
	interactive := take("interactive", "key", "chat")
	live := take("realtime", "key", "live_translate")
	other := take("batch", "other", "ocr")
	other.Finish(200, "")
	a.Finish(200, "")
	a.Finish(429, "50")
	b.Finish(200, "")
	interactive.Finish(200, "")
	live.Finish(200, "")
	take("batch", "key", "chat").Finish(200, "")
}
func TestQuotaRPMAndRetryAfter(t *testing.T) {
	now := time.Date(2026, 4, 9, 1, 2, 3, 0, time.UTC)
	q := NewQuota(8, 5)
	q.now = func() time.Time { return now }
	route := Route{Provider: "siliconflow", Capability: "ocr"}
	take := func() *Permit {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		p, err := q.Acquire(ctx, route, "key", "realtime")
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	blocked := func() {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Millisecond)
		defer cancel()
		if _, err := q.Acquire(ctx, route, "key", "realtime"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	}
	take().Finish(429, "10")
	now = now.Add(9 * time.Second)
	blocked()
	now = now.Add(2 * time.Second)
	p := take()
	if p.bucket.limit != 4 {
		t.Fatal(p.bucket.limit)
	}
	p.Finish(429, now.Add(20*time.Second).Format(http.TimeFormat))
	now = now.Add(19 * time.Second)
	blocked()
	now = now.Add(2 * time.Second)
	for range 3 {
		take().Finish(200, "")
	}
	blocked()
	now = now.Add(time.Minute)
	p = take()
	if p.bucket.limit <= 2 || p.bucket.limit >= 8 {
		t.Fatal("no gradual recovery", p.bucket.limit)
	}
	p.Finish(200, "")
}

func TestQueuedLiveWinsBeforeInteractiveAndBatch(t *testing.T) {
	q := NewQuota(1, 10)
	route := Route{Provider: "qwen"}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	first, err := q.Acquire(ctx, route, "k", "batch")
	if err != nil {
		t.Fatal(err)
	}
	arrivals := make(chan string, 3)
	for _, kind := range []string{"batch", "interactive", "realtime"} {
		go func() {
			p, err := q.Acquire(ctx, route, "k", kind)
			if err != nil {
				arrivals <- "error"
				return
			}
			arrivals <- kind
			p.Finish(200, "")
		}()
	}
	for {
		q.mu.Lock()
		ready := first.bucket.waiting == [3]int{1, 1, 1}
		q.mu.Unlock()
		if ready {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	first.Finish(200, "")
	for _, kind := range []string{"realtime", "interactive", "batch"} {
		if got := <-arrivals; got != kind {
			t.Fatalf("got %s first, wanted %s", got, kind)
		}
	}
}
