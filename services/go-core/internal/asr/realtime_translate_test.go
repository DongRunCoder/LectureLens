package asr

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestRealtimeShortWindowAndFillers(t *testing.T) {
	for _, tc := range []struct {
		gap  int64
		rev  uint64
		want int
	}{{799, 1, 2}, {800, 1, 1}, {100, 2, 1}} {
		ctx, cancel := context.WithCancel(t.Context())
		batches := make(chan []Sentence, 4)
		tr := NewRealtimeTranslator()
		go tr.Run(ctx, func(_ context.Context, b []Sentence) { batches <- b })
		tr.Submit(Sentence{Text: "For example", EndMS: 400, Revision: 1})
		tr.Submit(Sentence{Text: "The matrix is invertible", StartMS: 400 + tc.gap, Revision: tc.rev})
		select {
		case got := <-batches:
			if len(got) != tc.want {
				t.Errorf("batch %+v, want %d", got, tc.want)
			}
		case <-time.After(time.Second):
			t.Error("batch blocked")
		}
		cancel()
	}
	for _, s := range []string{"Okay.", "Right?", "Yeah."} {
		if Filler(s) == "" {
			t.Error(s)
		}
	}
}

func TestRealtimeAtMostTwoWorkers(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var active, maxActive atomic.Int32
	tr := NewRealtimeTranslator()
	hold := make(chan struct{})
	done := make(chan bool, 12)
	go tr.Run(ctx, func(_ context.Context, b []Sentence) {
		n := active.Add(1)
		if n > maxActive.Load() {
			maxActive.Store(n)
		}
		<-hold
		active.Add(-1)
		done <- true
	})
	for range 12 {
		if !tr.Submit(Sentence{Text: "This is a full sentence."}) {
			t.Fatal("queue rejected")
		}
	}
	deadline := time.After(2 * time.Second)
	for active.Load() < 2 {
		select {
		case <-deadline:
			t.Fatal("workers not started")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	close(hold)
	for range 12 {
		select {
		case <-done:
		case <-deadline:
			t.Fatal("stalled")
		}
	}
	if maxActive.Load() > 2 {
		t.Fatal(maxActive.Load())
	}
}
