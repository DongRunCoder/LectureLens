package server

import (
	"encoding/json"
	"sync"
	"time"
)

type LiveSessionState struct {
	Active               bool   `json:"active"`
	LectureID            string `json:"lecture_id,omitempty"`
	CourseID             string `json:"course_id,omitempty"`
	LectureTitle         string `json:"lecture_title,omitempty"`
	ASRMode              string `json:"asr_mode,omitempty"`
	BailianASRConfigured bool   `json:"bailian_asr_configured"`
	ElapsedMS            int64  `json:"elapsed_ms"`
	PendingOffline       int    `json:"pending_offline"`
	NextSeqIndex         int    `json:"next_seq_index"`
	Notice               string `json:"notice,omitempty"`
	UpdatedAt            string `json:"updated_at"`
}

type LiveEvent struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

type LiveHub struct {
	mu      sync.RWMutex
	session LiveSessionState
	subs    map[chan []byte]struct{}
}

func NewLiveHub() *LiveHub {
	return &LiveHub{
		session: LiveSessionState{Active: false, UpdatedAt: time.Now().UTC().Format(time.RFC3339)},
		subs:    make(map[chan []byte]struct{}),
	}
}

func (h *LiveHub) Session() LiveSessionState {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.session
}

func (h *LiveHub) UpdateSession(mutator func(*LiveSessionState)) LiveSessionState {
	h.mu.Lock()
	mutator(&h.session)
	h.session.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	snap := h.session
	h.publishLocked("session", snap)
	h.mu.Unlock()
	return snap
}

func (h *LiveHub) Subscribe() (<-chan []byte, func()) {
	ch := make(chan []byte, 32)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	snap := h.session

	if payload, err := json.Marshal(LiveEvent{Type: "session", Data: snap}); err == nil {
		select {
		case ch <- payload:
		default:
		}
	}
	h.mu.Unlock()

	unsub := func() {
		h.mu.Lock()
		if _, ok := h.subs[ch]; ok {
			delete(h.subs, ch)
			close(ch)
		}
		h.mu.Unlock()
	}
	return ch, unsub
}

func (h *LiveHub) Publish(eventType string, data any) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	h.publishLocked(eventType, data)
}

func (h *LiveHub) publishLocked(eventType string, data any) {
	payload, err := json.Marshal(LiveEvent{Type: eventType, Data: data})
	if err != nil {
		return
	}
	for ch := range h.subs {
		select {
		case ch <- payload:
		default:
			// Slow consumer: drop non-blocking event rather than stalling audio ingestion.
		}
	}
}
