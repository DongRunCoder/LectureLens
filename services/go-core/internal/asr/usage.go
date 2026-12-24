package asr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

// Meter is scoped to one lecture. It never holds the recognition credential.
type Meter struct {
	Repo                        *repo.Repository
	CourseID, LectureID, Region string
	Keyterms                    bool
}

func (m Meter) record(row repo.UsageLog, start time.Time) {
	if m.Repo == nil {
		return
	}
	row.CourseID, row.LectureID = m.CourseID, m.LectureID
	row.LatencyMS = time.Since(start).Milliseconds()
	row.RateSource, row.RateVersion = "reference", "audio-v1"
	row.PriceStatus = "estimated"
	// Base estimates from https://help.aliyun.com/zh/model-studio/model-pricing
	// and https://deepgram.com/pricing. No account discounts or rounding.
	switch {
	case row.UsageSource == "local":
		row.PriceStatus = "local"
		row.RateSource = "local"
	case row.Model == "fun-asr-realtime":
		row.Currency = "CNY"
		row.EstimatedCost = .00033 * row.AudioSeconds
		if m.Region == "ap-southeast-1" {
			row.EstimatedCost *= 2
			row.RateVersion += "-sg"
		}
	case row.Model == "nova-3":
		row.Currency = "USD"
		row.EstimatedCost = .0048 * row.AudioSeconds / 60
		if m.Keyterms {
			row.EstimatedCost += .0013 * row.AudioSeconds / 60
			row.RateVersion += "-keyterms"
		}
	case row.Model == "deepgram-nova-2":
		row.Currency = "USD"
		row.EstimatedCost = .0043 * row.AudioSeconds / 60
		row.RateVersion = "legacy-nova2-batch"
	default:
		row.PriceStatus = "unknown_rate"
		row.RateSource = ""
	}
	if row.UsageSource == "missing" && row.PriceStatus == "estimated" {
		row.PriceStatus = "missing_usage"
	}
	_, _ = m.Repo.RecordUsage(context.Background(), row)
}
func (m Meter) OpenFailed(provider, model string, status int, start time.Time) {
	code := fmt.Sprintf("http_%d", status)
	if status == 0 {
		code = "cancelled"
	}
	m.record(repo.UsageLog{Provider: provider, Model: model, FeatureTag: "live_asr", Capability: "live_asr", RequestKind: "realtime", Status: code, UsageSource: "sent_samples"}, start)
}

type meteredLive struct {
	LiveSession
	meter     Meter
	start     time.Time
	mu        sync.Mutex
	row       repo.UsageLog
	samples   int64
	closed    bool
	closeOnce sync.Once
	closeErr  error
}

func (m Meter) Live(s LiveSession, provider, model string, start time.Time) LiveSession {
	row := repo.UsageLog{Provider: provider, Model: model, FeatureTag: "live_asr", Capability: "live_asr", RequestKind: "realtime", UsageSource: "sent_samples", Status: "interrupted"}
	if provider == "local_vad" {
		row.UsageSource = "local"
	}
	return &meteredLive{LiveSession: s, meter: m, start: start, row: row}
}
func (s *meteredLive) SendPCM(pcm []byte) error {
	if len(pcm) == 0 || len(pcm)%2 != 0 {
		return errors.New("invalid PCM16 frame")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return io.ErrClosedPipe
	}
	if err := s.LiveSession.SendPCM(pcm); err != nil {
		s.row.Status = "send_error"
		return err
	}
	s.samples += int64(len(pcm) / 2)
	return nil
}
func (s *meteredLive) Finish() error {
	err := s.LiveSession.Finish()
	if err != nil {
		s.mu.Lock()
		s.row.Status = "finish_error"
		s.mu.Unlock()
	}
	return err
}
func (s *meteredLive) Next() (BailianSentence, error) {
	sentence, err := s.LiveSession.Next()
	if err != nil {
		s.mu.Lock()
		if s.row.Status == "interrupted" {
			if errors.Is(err, io.EOF) {
				s.row.Status = "ok"
			} else {
				s.row.Status = "read_error"
			}
		}
		s.mu.Unlock()
	}
	return sentence, err
}
func (s *meteredLive) Close() error {
	s.closeOnce.Do(func() {
		// Close the transport first so an in-flight write can return.
		s.closeErr = s.LiveSession.Close()
		s.mu.Lock()
		s.closed = true
		row := s.row
		row.AudioSeconds = float64(s.samples) / 16000
		s.mu.Unlock()
		if provider, ok := s.LiveSession.(interface{ reportedSeconds() float64 }); ok && row.AudioSeconds > 0 {
			if n := provider.reportedSeconds(); n > 0 {
				row.AudioSeconds = n
				row.UsageSource = "provider"
			}
		}
		s.meter.record(row, s.start)
	})
	return s.closeErr
}
