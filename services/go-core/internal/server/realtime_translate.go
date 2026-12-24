package server

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

type cachedTranslation struct {
	revision uint64
	text     string
	pending  bool
}

func (s *Server) startRealtime(ctx context.Context, take *liveASRTake, state LiveSessionState, glossary []repo.GlossaryTerm) func() {
	t := asr.NewRealtimeTranslator()
	take.translator = t
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		t.Run(ctx, func(ctx context.Context, batch []asr.Sentence) {
			s.translateFinals(ctx, take, state, glossary, batch)
		})
	}()
	return func() {
		<-finished
		s.liveASR.mu.Lock()
		for id, entry := range take.translations {
			if entry.pending {
				delete(take.translations, id)
			}
		}
		s.liveASR.mu.Unlock()
		notifyAudioWorker(s.translationAvailable)
	}
}

func (s *Server) translateFinals(ctx context.Context, take *liveASRTake, state LiveSessionState, glossary []repo.GlossaryTerm, batch []asr.Sentence) {
	defer func() {
		s.liveASR.mu.Lock()
		for _, item := range batch {
			if take.translations[item.ID].pending {
				delete(take.translations, item.ID)
			}
		}
		s.liveASR.mu.Unlock()
		notifyAudioWorker(s.translationAvailable)
	}()
	key, ok := s.resolveChatKey()
	if !ok || s.deps.Vault.ChatRevision() != batch[0].Revision {
		return
	}
	items := make([]llm.TranslationItem, 0, len(batch))
	for _, item := range batch {
		items = append(items, llm.TranslationItem{ID: item.ID, Text: item.Text})
	}
	// The translator owns the shared timeout for the complete provider chain.
	var raw strings.Builder
	shown := make(map[string]string)
	ctx = llm.WithStream(ctx, "live_translate", func(d llm.Delta) error {
		if d.Content == "" {
			return nil
		}
		raw.WriteString(d.Content)
		for _, item := range batch {
			// Require the echoed ID before attributing a partial JSON field to a sentence.
			_, tail, found := strings.Cut(raw.String(), `"`+item.ID+`"`)
			if !found {
				continue
			}
			tail, _, _ = strings.Cut(tail, "}")
			zh := llm.StringField(tail, "zh")
			if strings.HasPrefix(zh, shown[item.ID]) && len(zh) > len(shown[item.ID]) {
				delta := zh[len(shown[item.ID]):]
				if err := s.publishTranslation(take, item, delta, false); err != nil {
					return err
				}
				shown[item.ID] = zh
			}
		}
		return nil
	})
	result, err := s.deps.DeepSeek.TranslateSegments(ctx, key, "", state.LectureTitle, state.CourseID, take.lectureID, glossary, batch[0].Previous, items)
	if err != nil || ctx.Err() != nil {
		return
	}
	for _, item := range batch {
		zh := result[item.ID]
		if zh == "" || utf8.RuneCountInString(zh) > 4000 {
			continue
		}
		if shown[item.ID] == "" {
			_ = s.publishTranslation(take, item, zh, false)
		}
		_ = s.publishTranslation(take, item, zh, true)
	}
}

func (s *Server) publishTranslation(take *liveASRTake, item asr.Sentence, text string, final bool) error {
	return s.deps.Vault.GuardLive(take.done, &item.Revision, func() error {
		event := "asr_translation_delta"
		data := map[string]any{"lecture_id": take.lectureID, "sentence_id": item.ID, "latency_ms": time.Since(item.Received).Milliseconds(), "text": text}
		if final {
			event = "asr_translation_final"
			data["zh_translation"] = text
			s.liveASR.mu.Lock()
			take.translations[item.ID] = cachedTranslation{revision: item.Revision, text: text}
			s.liveASR.mu.Unlock()
		} else {
			data["delta"] = text
		}
		s.deps.Hub.Publish(event, data)
		return nil
	})
}

func (s *Server) queueTranslation(take *liveASRTake, item asr.Sentence) {
	if take.translator == nil {
		return
	}
	if phrase := asr.Filler(item.Text); phrase != "" {
		_ = s.publishTranslation(take, item, phrase, false)
		_ = s.publishTranslation(take, item, phrase, true)
	} else if take.translator.Submit(item) {
		return
	}
	s.liveASR.mu.Lock()
	if take.translations[item.ID].pending {
		delete(take.translations, item.ID)
	}
	s.liveASR.mu.Unlock()
	notifyAudioWorker(s.translationAvailable)
}

// A WAV can arrive before, during or after a streamed translation. If it wins
// the race, the regular worker consumes the same cache after the final event.
func (a *liveASRRegistry) translation(id string, revision uint64) cachedTranslation {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, take := range a.takes {
		if cached, ok := take.translations[id]; ok && cached.revision == revision {
			select {
			case <-take.done:
				return cachedTranslation{}
			default:
				return cached
			}
		}
	}
	return cachedTranslation{}
}
