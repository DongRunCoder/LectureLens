package asr

import (
	"context"
	"strings"
	"sync"
	"time"
)

type Sentence struct {
	ID, Text       string
	StartMS, EndMS int64
	Received       time.Time
	Revision       uint64
	Previous       []string
}

func Filler(text string) string {
	switch strings.Trim(strings.ToLower(text), " \t\n.!?,。？！") {
	case "okay", "ok":
		return "好的。"
	case "right":
		return "对吧？"
	case "yeah", "yes":
		return "是的。"
	}
	return ""
}

type RealtimeTranslator struct{ queue chan Sentence }

func NewRealtimeTranslator() *RealtimeTranslator {
	return &RealtimeTranslator{queue: make(chan Sentence, 32)}
}

// A slow model must never backpressure the ASR reader. Queue overflow leaves
// the corresponding item to the durable translation worker.
func (t *RealtimeTranslator) Submit(s Sentence) bool {
	select {
	case t.queue <- s:
		return true
	default:
		return false
	}
}

func (t *RealtimeTranslator) Run(ctx context.Context, translate func(context.Context, []Sentence)) {
	batches := make(chan []Sentence)
	var workers sync.WaitGroup
	for range 2 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for items := range batches {
				translate(ctx, items)
			}
		}()
	}
	defer workers.Wait()
	defer close(batches)
	send := func(items ...Sentence) bool {
		select {
		case batches <- items:
			return true
		case <-ctx.Done():
			return false
		}
	}
	var pending *Sentence
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if pending != nil && !send(*pending) {
				return
			}
			pending = nil
		case current := <-t.queue:
			if pending != nil {
				timer.Stop()
				prev := *pending
				pending = nil
				if current.Revision == prev.Revision && current.StartMS-prev.EndMS < 800 {
					if !send(prev, current) {
						return
					}
					continue
				}
				if !send(prev) {
					return
				}
			}
			if len(strings.Fields(current.Text)) < 4 {
				pending = &current
				timer.Reset(800 * time.Millisecond)
			} else if !send(current) {
				return
			}
		}
	}
}
