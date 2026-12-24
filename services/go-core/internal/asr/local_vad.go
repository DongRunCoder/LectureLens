package asr

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"time"
)

// SendPCM has one writer. Next owns the worker calls and the sentence clock.
// Keep a bounded queue so slow inference falls back to the durable WAV queue.
type localVAD struct {
	ctx             context.Context
	cancel          context.CancelFunc
	worker          WorkerCaller
	prompt          string
	language, model string
	pcm             []byte
	frames          chan []byte
	offset, id      int64
	pending         []BailianSentence
}

func OpenLocalVAD(ctx context.Context, w WorkerCaller, terms []string) LiveSession {
	return OpenLocalModel(ctx, w, terms, "en", "")
}
func OpenLocalModel(ctx context.Context, w WorkerCaller, terms []string, language, model string) LiveSession {
	ctx, cancel := context.WithCancel(ctx)
	prompt := []rune(strings.Join(terms, ", "))
	return &localVAD{language: language, model: model, ctx: ctx, cancel: cancel, worker: w, prompt: string(prompt[:min(1800, len(prompt))]), frames: make(chan []byte, 4)}
}
func (s *localVAD) Close() error  { s.cancel(); return nil }
func (s *localVAD) Finish() error { defer close(s.frames); return s.flush() }
func (s *localVAD) flush() error {
	if len(s.pcm) == 0 {
		return nil
	}
	select {
	case <-s.ctx.Done():
		return s.ctx.Err()
	case s.frames <- s.pcm:
		s.pcm = nil
		return nil
	default:
		return errors.New("offline worker busy")
	}
}
func (s *localVAD) SendPCM(data []byte) error {
	const perMS = 32
	for len(data) > 0 {
		n := min(len(data), 8000*perMS-len(s.pcm))
		s.pcm = append(s.pcm, data[:n]...)
		data = data[n:]
		if len(s.pcm) < 1500*perMS {
			continue
		}
		// Prefer a quiet boundary. Silero then performs the actual speech detection.
		tail := s.pcm[len(s.pcm)-200*perMS:]
		var power int64
		for i := 0; i < len(tail); i += 2 {
			v := int64(int16(binary.LittleEndian.Uint16(tail[i:])))
			power += v * v
		}
		if len(s.pcm) >= 8000*perMS || power <= int64(len(tail)/2)*180*180 {
			if err := s.flush(); err != nil {
				return err
			}
		}
	}
	return nil
}
func (s *localVAD) Next() (BailianSentence, error) {
	for len(s.pending) == 0 {
		select {
		case <-s.ctx.Done():
			return BailianSentence{}, s.ctx.Err()
		case pcm, ok := <-s.frames:
			if !ok {
				return BailianSentence{}, io.EOF
			}
			var out struct{ Segments []Utterance }
			ctx, cancel := context.WithTimeout(s.ctx, 50*time.Second)
			err := s.worker.PostJSON(ctx, "/v1/asr/vad-transcribe", map[string]any{"pcm": pcm, "initial_prompt": s.prompt, "language": s.language, "model_id": s.model}, &out)
			cancel()
			if err != nil {
				return BailianSentence{}, err
			}
			if out.Segments == nil {
				return BailianSentence{}, errors.New("missing local segments")
			}
			length := int64(len(pcm) / 32)
			for _, seg := range normalizeUtterances(TranscribeRequest{EndMS: length}, out.Segments) {
				s.id++
				s.pending = append(s.pending, BailianSentence{ID: s.id, BeginMS: s.offset + seg.StartMS, EndMS: s.offset + seg.EndMS, Text: seg.Text, Final: true})
			}
			s.offset += length
		}
	}
	next := s.pending[0]
	s.pending = s.pending[1:]
	return next, nil
}
