package asr

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// LiveSession exposes the same final/partial timeline to both providers.
type LiveSession interface {
	SendPCM([]byte) error
	Next() (BailianSentence, error)
	Finish() error
	Close() error
}

type deepgramSession struct {
	conn    *websocket.Conn
	stop    func() bool
	stable  BailianSentence
	ended   bool
	seconds atomic.Uint64
}

const DeepgramEndpoint = "wss://api.deepgram.com/v1/listen"

func OpenDeepgram(ctx context.Context, endpoint, key string, terms []string, proxy func(*http.Request) (*url.URL, error), language ...string) (LiveSession, int, error) {
	if (endpoint != DeepgramEndpoint && (!strings.HasPrefix(endpoint, "ws://127.0.0.1:") || !validBailianEndpoint(endpoint, "wss", "ws"))) || key == "" {
		return nil, 400, errors.New("invalid Deepgram endpoint or key")
	}
	u, _ := url.Parse(endpoint)
	q := url.Values{"model": {"nova-3"}, "encoding": {"linear16"}, "sample_rate": {"16000"}, "channels": {"1"}, "interim_results": {"true"}, "endpointing": {"500"}, "punctuate": {"true"}}
	if len(language) > 0 {
		switch language[0] {
		case "zh", "en":
			q.Set("language", language[0])
		case "auto":
			q.Set("language", "multi")
			q.Add("language_hint", "en")
			q.Add("language_hint", "zh")
		}
	}
	budget := 0
	for _, term := range terms {
		budget += len(strings.Fields(term))
		if budget > 80 || len(q.Encode())+len(url.QueryEscape(term)) > 4000 {
			break
		}
		q.Add("keyterm", term)
	}
	u.RawQuery = q.Encode()
	dialer := liveDialer(proxy)
	conn, res, err := dialer.DialContext(ctx, u.String(), http.Header{"Authorization": {"Token " + key}})
	if err != nil {
		code := 502
		if res != nil {
			code = res.StatusCode
			res.Body.Close()
			return nil, code, &OpenError{Status: code, RetryAfter: res.Header.Get("Retry-After")}
		}
		return nil, code, errors.New("Deepgram connection failed")
	}
	conn.SetReadLimit(1 << 20)
	return &deepgramSession{conn: conn, stop: context.AfterFunc(ctx, func() { conn.Close() })}, 200, nil
}

func (d *deepgramSession) reportedSeconds() float64 { return math.Float64frombits(d.seconds.Load()) }
func (d *deepgramSession) Close() error             { d.stop(); return d.conn.Close() }
func (d *deepgramSession) SendPCM(pcm []byte) error {
	d.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return d.conn.WriteMessage(websocket.BinaryMessage, pcm)
}
func (d *deepgramSession) Finish() error {
	d.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	return d.conn.WriteJSON(map[string]string{"type": "CloseStream"})
}
func (d *deepgramSession) flush() BailianSentence {
	out := d.stable
	out.Final = true
	d.stable = BailianSentence{ID: out.ID + 1}
	return out
}
func (d *deepgramSession) Next() (BailianSentence, error) {
	for !d.ended {
		var msg struct {
			Type            string
			Start, Duration float64
			Final           bool `json:"is_final"`
			Endpoint        bool `json:"speech_final"`
			Channel         struct{ Alternatives []struct{ Transcript string } }
		}
		d.conn.SetReadDeadline(time.Now().Add(35 * time.Second))
		err := d.conn.ReadJSON(&msg)
		if err != nil && !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
			return BailianSentence{}, errors.New("Deepgram stream interrupted")
		}
		if err != nil || msg.Type == "Metadata" {
			if msg.Type == "Metadata" && msg.Duration > 0 {
				d.seconds.Store(math.Float64bits(msg.Duration))
			}
			d.ended = true
			if d.stable.Text != "" {
				return d.flush(), nil
			}
			break
		}
		if msg.Type == "Error" {
			return BailianSentence{}, errors.New("Deepgram reported an error")
		}
		if msg.Type != "Results" {
			continue
		}
		var text string
		if len(msg.Channel.Alternatives) > 0 {
			text = strings.TrimSpace(msg.Channel.Alternatives[0].Transcript)
		}
		if text == "" {
			if msg.Endpoint && d.stable.Text != "" {
				return d.flush(), nil
			}
			continue
		}
		// is_final freezes a span, speech_final ends the utterance. A subsequent
		// interim only replaces the uncommitted suffix.
		span := d.stable
		if span.Text == "" {
			span.BeginMS = int64(math.Round(msg.Start * 1000))
		}
		span.EndMS = int64(math.Round((msg.Start + msg.Duration) * 1000))
		span.Text = strings.TrimSpace(span.Text + " " + text)
		if len(span.Text) > 16000 {
			return BailianSentence{}, errors.New("Deepgram span too large")
		}
		if msg.Final || msg.Endpoint {
			d.stable = span
		}
		if msg.Endpoint || msg.Final && span.EndMS-span.BeginMS >= 10000 {
			return d.flush(), nil
		}
		return span, nil
	}
	return BailianSentence{}, io.EOF
}
