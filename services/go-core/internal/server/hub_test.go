package server

import (
	"encoding/json"
	"testing"
	"time"
)

func hubFrame(t *testing.T, ch <-chan []byte) LiveEvent {
	t.Helper()
	select {
	case raw := <-ch:
		var e LiveEvent
		if err := json.Unmarshal(raw, &e); err != nil {
			t.Fatal(err)
		}
		return e
	case <-time.After(time.Second):
		t.Fatal("event not received")
	}
	return LiveEvent{}
}
func TestLiveHubResumeKeepsOnlyCriticalFrames(t *testing.T) {
	h := NewLiveHub()
	ch, stop := h.Subscribe()
	cursor := hubFrame(t, ch).ID
	stop()
	h.Publish("asr_translation_delta", "draft")
	for i := range 200 {
		h.Publish("segment", i)
	}
	replay, release := h.SubscribeFrom(cursor)
	defer release()
	h.Publish("bookmark", "new")
	for i := range 200 {
		e := hubFrame(t, replay)
		if e.Type != "segment" || int(e.Data.(float64)) != i || e.ID == "" {
			t.Fatal(i, e)
		}
	}
	if hubFrame(t, replay).Type != "session" || hubFrame(t, replay).Type != "bookmark" {
		t.Fatal("snapshot/live boundary")
	}
	h.Publish("segment", 201)
	for _, id := range []string{cursor, "another:0", "malformed"} {
		gap, closeGap := h.SubscribeFrom(id)
		if hubFrame(t, gap).Type != "resync_required" || hubFrame(t, gap).Type != "session" {
			t.Fatal("missing gap")
		}
		closeGap()
	}
}
func TestLiveHubSlowConsumerReceivesGap(t *testing.T) {
	h := NewLiveHub()
	ch, stop := h.Subscribe()
	defer stop()
	if cap(ch) != 256 {
		t.Fatal(cap(ch))
	}
	for range 500 {
		h.Publish("status", 1)
	}
	if hubFrame(t, ch).Type != "resync_required" {
		t.Fatal("silent overflow")
	}
	if _, open := <-ch; open {
		t.Fatal("expected reconnect after overflow")
	}
}

func TestLiveHubConcurrentSubscribeNoMissOrRepeat(t *testing.T) {
	h := NewLiveHub()
	ch, stop := h.Subscribe()
	cursor := hubFrame(t, ch).ID
	stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 150 {
			h.Publish("segment", i)
		}
	}()
	stream, release := h.SubscribeFrom(cursor)
	defer release()
	<-done
	for i := range 150 {
		e := hubFrame(t, stream)
		if e.Type == "session" {
			e = hubFrame(t, stream)
		}
		if e.Type != "segment" || e.Data != float64(i) {
			t.Fatal(i, e)
		}
	}
}
