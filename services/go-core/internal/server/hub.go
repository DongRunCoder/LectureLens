package server

import (
	"crypto/rand"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"
)

type LiveSessionState struct {
	CaptureID            string `json:"capture_id,omitempty"`
	Paused               bool   `json:"paused"`
	AudioLocalOnly       bool   `json:"audio_local_only"`
	TextCloudAllowed     bool   `json:"text_cloud_allowed"`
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
	ID   string `json:"id,omitempty"`
	Type string `json:"type"`
	Data any    `json:"data"`
}

type historyEvent struct {
	seq  uint64
	data []byte
}

type LiveHub struct {
	instance          string
	sequence, evicted uint64
	history           []historyEvent
	mu                sync.RWMutex
	session           LiveSessionState
	subs              map[chan []byte]struct{}
}

func NewLiveHub() *LiveHub {
	return &LiveHub{
		instance: rand.Text(),
		session:  LiveSessionState{Active: false, UpdatedAt: time.Now().UTC().Format(time.RFC3339)},
		subs:     make(map[chan []byte]struct{}),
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

func (h *LiveHub) Subscribe() (<-chan []byte, func()) { return h.SubscribeFrom("") }

func (h *LiveHub) frame(kind string, data any) []byte {
	payload, _ := json.Marshal(LiveEvent{ID: h.instance + ":" + strconv.FormatUint(h.sequence, 10), Type: kind, Data: data})
	return payload
}

// A single lock covers cursor validation, replay, the session snapshot and
// registration. No network writes take place under it.
func (h *LiveHub) SubscribeFrom(cursor string) (<-chan []byte, func()) {
	ch := make(chan []byte, 256)
	h.mu.Lock()
	if cursor != "" {
		instance, raw, _ := strings.Cut(cursor, ":")
		last, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || instance != h.instance || last < h.evicted || last > h.sequence {
			ch <- h.frame("resync_required", map[string]string{"reason": "history_gap"})
		} else {
			for _, entry := range h.history {
				if entry.seq > last {
					ch <- entry.data
				}
			}
		}
	}
	ch <- h.frame("session", h.session)
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if _, ok := h.subs[ch]; ok {
			delete(h.subs, ch)
			close(ch)
		}
	}
}

func (h *LiveHub) Publish(eventType string, data any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.publishLocked(eventType, data)
}

func (h *LiveHub) publishLocked(eventType string, data any) {
	h.sequence++
	payload := h.frame(eventType, data)
	if payload == nil {
		return
	}
	switch eventType {
	case "asr_draft", "asr_translation_delta", "asr_final_preview":
	// Transient partial text cannot safely be appended twice.
	default:
		if len(h.history) == 200 {
			h.evicted = h.history[0].seq
			h.history[0] = historyEvent{}
			h.history = h.history[1:]
		}
		h.history = append(h.history, historyEvent{h.sequence, payload})
	}
	for ch := range h.subs {
		select {
		case ch <- payload:
		default:
			// Only publishers add frames. Drain the backlog and force the slow
			// subscriber to rebuild authoritative state without blocking capture.
			delete(h.subs, ch)
			for len(ch) > 0 {
				select {
				case <-ch:
				default:
				}
			}
			ch <- h.frame("resync_required", map[string]string{"reason": "slow_consumer"})
			close(ch)
		}
	}
}
