// bailian-fixture is a loopback-only protocol fixture for Windows audio acceptance.
package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const fixtureKey = "sk-bailian-windows-fixture"
const vocabularyID = "windows-fixture-terms"

type attempt struct {
	Hotwords       bool    `json:"hotwords"`
	AudioBytes     int     `json:"audio_bytes"`
	PeakRMS        float64 `json:"peak_rms"`
	StartSignalAt  int64   `json:"start_signal_at"`
	EndSignalAt    int64   `json:"end_signal_at"`
	LiveFinalAt    int64   `json:"live_final_at"`
	FirstPartialAt int64   `json:"first_partial_at"`
	Finished       bool    `json:"finished"`
	Armed          bool    `json:"-"`
}

type fixture struct {
	mu       sync.Mutex
	attempts []*attempt
	words    json.RawMessage
	armNext  bool
}

func main() {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	f := fixture{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api-ws/v1/inference", f.serveAudio)
	mux.HandleFunc("POST /api/v1/services/audio/asr/customization", f.serveVocabulary)
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		writeJSON(w, f.attempts)
	})
	mux.HandleFunc("POST /arm", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.armNext = true
		w.WriteHeader(http.StatusNoContent)
	})
	fmt.Println(listener.Addr().String())
	log.Fatal((&http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second}).Serve(listener))
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func (f *fixture) serveVocabulary(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+fixtureKey {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var request struct {
		Input struct {
			Action     string          `json:"action"`
			Prefix     string          `json:"prefix"`
			Vocabulary json.RawMessage `json:"vocabulary"`
		} `json:"input"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&request); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	id := "vocab-" + request.Input.Prefix + "-" + vocabularyID
	var output any
	switch request.Input.Action {
	case "list_vocabulary":
		output = map[string]any{"vocabulary_list": []any{}}
	case "create_vocabulary":
		f.words = request.Input.Vocabulary
		output = map[string]any{"vocabulary_id": id}
	case "query_vocabulary":
		output = map[string]any{"target_model": "fun-asr-realtime", "vocabulary": f.words, "status": "OK"}
	default:
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"output": output})
}

func (f *fixture) serveAudio(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+fixtureKey {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	upgrader := websocket.Upgrader{}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(1 << 20)
	_ = conn.SetReadDeadline(time.Now().Add(45 * time.Second))
	var run struct {
		Header struct {
			TaskID string `json:"task_id"`
			Action string `json:"action"`
		} `json:"header"`
		Payload struct {
			Parameters struct {
				VocabularyID string `json:"vocabulary_id"`
			} `json:"parameters"`
		} `json:"payload"`
	}
	if err := conn.ReadJSON(&run); err != nil || run.Header.Action != "run-task" {
		return
	}
	send := func(kind string, payload any) error {
		_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
		return conn.WriteJSON(map[string]any{
			"header": map[string]string{"task_id": run.Header.TaskID, "event": kind}, "payload": payload,
		})
	}
	a := &attempt{Hotwords: strings.HasSuffix(run.Payload.Parameters.VocabularyID, vocabularyID)}
	f.mu.Lock()
	a.Armed = f.armNext
	f.armNext = false
	f.attempts = append(f.attempts, a)
	f.mu.Unlock()
	if send("task-started", map[string]any{}) != nil {
		return
	}
	var beginMS, lastAudibleMS int
	partial := "The Hesian matrix"
	final := "The Hesian matrix records curvature. 这个矩阵描述曲率。"
	if a.Hotwords {
		partial = "The Hessian matrix"
		final = "The Hessian matrix records curvature. 这个矩阵描述曲率。"
	}
	sentence := func(text string, endMS int, end bool) error {
		return send("result-generated", map[string]any{"output": map[string]any{"sentence": map[string]any{
			"sentence_id": 1, "begin_time": beginMS, "end_time": endMS, "text": text, "sentence_end": end,
		}}})
	}
	for {
		kind, body, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if kind == websocket.TextMessage {
			var control struct {
				Header struct {
					Action string `json:"action"`
				} `json:"header"`
			}
			if json.Unmarshal(body, &control) == nil && control.Header.Action == "finish-task" {
				f.mu.Lock()
				a.Finished = true
				f.mu.Unlock()
				_ = send("task-finished", map[string]any{})
				return
			}
			continue
		}
		if kind != websocket.BinaryMessage || len(body) == 0 || len(body)%2 != 0 {
			continue
		}
		rms := audioRMS(body)
		now := time.Now().UnixMilli()
		f.mu.Lock()
		startMS := a.AudioBytes / 32
		a.AudioBytes += len(body)
		endMS := a.AudioBytes / 32
		a.PeakRMS = max(a.PeakRMS, rms)
		if a.Armed && rms >= 65 {
			if a.StartSignalAt == 0 {
				a.StartSignalAt = now
				beginMS = startMS
			}
			a.EndSignalAt = now
			lastAudibleMS = endMS
		}
		sendPartial := a.StartSignalAt != 0 && a.FirstPartialAt == 0 && endMS-beginMS >= 350
		if sendPartial {
			a.FirstPartialAt = now
		}
		sendFinal := a.FirstPartialAt != 0 && a.LiveFinalAt == 0 && endMS-beginMS >= 2000 && endMS-lastAudibleMS >= 800
		if sendFinal {
			a.LiveFinalAt = now
		}
		f.mu.Unlock()
		if sendPartial && sentence(partial, endMS, false) != nil {
			return
		}
		if sendFinal && sentence(final, lastAudibleMS, true) != nil {
			return
		}
	}
}

func audioRMS(pcm []byte) float64 {
	var energy float64
	for i := 0; i < len(pcm); i += 2 {
		sample := float64(int16(binary.LittleEndian.Uint16(pcm[i:])))
		energy += sample * sample
	}
	return math.Sqrt(energy / float64(len(pcm)/2))
}
