package server

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

// Only the normal durable recording queue is allowed to write speech segments.
// Each stream reserves its audio range and provides finalized results for chunks
// inside that range. After a restart, the unchanged durable queue is still the
// source of pending audio and will use the existing batch/offline route.
type liveASRRegistry struct {
	mu    sync.Mutex
	takes []*liveASRTake
}

type liveASRTake struct {
	route            liveRoute
	captureID        string
	cancel           context.CancelFunc
	sendMu           sync.Mutex
	translator       *asr.RealtimeTranslator
	translations     map[string]cachedTranslation
	id, lectureID    string
	provider         string
	done             <-chan struct{}
	start, stable    int64
	bytesSent        int64
	lastActive       time.Time
	active           bool
	guard            func(func() error) error
	finals           []repo.TranscriptSegment
	lastFinal        repo.TranscriptSegment
	fallbackThrough  int64
	translationOrder []string
	audioLevels      []liveASRAudioLevel
}

type liveASRAudioLevel struct {
	sentAt   time.Time
	from, to int64
	audible  bool
}

type liveASRChunkPlan struct {
	take     *liveASRTake
	done     <-chan struct{}
	provider string
	wait     bool
	ready    bool
	guard    func(func() error) error
	segments []repo.TranscriptSegment
}

func (a *liveASRRegistry) add(take *liveASRTake) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, existing := range a.takes {
		if existing.lectureID == take.lectureID && existing.active {
			return false
		}
	}
	a.takes = slices.DeleteFunc(a.takes, func(existing *liveASRTake) bool {
		return !existing.active && time.Since(existing.lastActive) > 2*time.Minute
	})
	if len(a.takes) >= 16 {
		a.takes = a.takes[1:]
	}
	a.takes = append(a.takes, take)
	return true
}

func (a *liveASRRegistry) sent(take *liveASRTake, pcm []byte) {
	// Near-digital silence is not evidence for a transcript. The deliberately
	// small threshold leaves quiet speech and ordinary microphone noise intact.
	var squareSum int64
	for i := 0; i+1 < len(pcm); i += 2 {
		value := int64(int16(binary.LittleEndian.Uint16(pcm[i : i+2])))
		squareSum += value * value
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	from := take.start + take.bytesSent/livePCMBytesPerMS
	take.bytesSent += int64(len(pcm))
	to := take.start + take.bytesSent/livePCMBytesPerMS
	const almostSilentRMS = 12
	take.audioLevels = append(take.audioLevels, liveASRAudioLevel{sentAt: time.Now(), from: from, to: to,
		audible: squareSum >= int64(len(pcm)/2)*almostSilentRMS*almostSilentRMS})
	if len(take.audioLevels) >= 1600 {
		take.audioLevels = append(take.audioLevels[:0], take.audioLevels[400:]...)
	}
	take.lastActive = time.Now()
}

// Measure from the PCM frame containing the last word. The upstream clock
// can run past the buffered range, in which case only processing time is known.
func (a *liveASRRegistry) audioTime(take *liveASRTake, end int64, fallback time.Time) time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	levels := take.audioLevels
	i := sort.Search(len(levels), func(i int) bool { return levels[i].to >= end })
	if i == len(levels) || levels[i].from >= end || levels[i].sentAt.IsZero() || levels[i].sentAt.After(fallback) {
		return fallback
	}
	return levels[i].sentAt
}

func (a *liveASRRegistry) isSilent(take *liveASRTake, begin, end int64, final bool) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	levels := take.audioLevels
	if len(levels) == 0 || begin < levels[0].from {
		return false
	}
	through := levels[len(levels)-1].to
	if !final && end <= begin {
		end = through
	}
	if end <= begin || end > through {
		return false
	}
	first := sort.Search(len(levels), func(i int) bool { return levels[i].to > begin })
	for _, level := range levels[first:] {
		if level.from >= end {
			break
		}
		if level.audible {
			return false
		}
	}
	return true
}

// Fence the last send without holding the registry lock across network I/O.
func (a *liveASRRegistry) interrupt(session LiveSessionState) {
	a.mu.Lock()
	var stopped []*liveASRTake
	for _, t := range a.takes {
		if t.active && t.lectureID == session.LectureID && t.captureID == session.CaptureID {
			t.active = false
			if t.cancel != nil {
				t.cancel()
			}
			stopped = append(stopped, t)
		}
	}
	a.mu.Unlock()
	for _, t := range stopped {
		t.sendMu.Lock()
		t.sendMu.Unlock()
	}
}

func (a *liveASRRegistry) end(take *liveASRTake) {
	a.mu.Lock()
	defer a.mu.Unlock()
	take.active = false
	take.route = liveRoute{}
	take.lastActive = time.Now()
}

func (a *liveASRRegistry) finished(take *liveASRTake) {
	a.mu.Lock()
	defer a.mu.Unlock()
	take.stable = max(take.stable, take.start+take.bytesSent/livePCMBytesPerMS)
}

func (a *liveASRRegistry) addFinal(take *liveASRTake, revision uint64, seg repo.TranscriptSegment) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if seg.StartMS < take.start || seg.EndMS <= seg.StartMS || seg.EndMS > take.start+take.bytesSent/livePCMBytesPerMS+500 {
		return false, errors.New("invalid live ASR final audio range")
	}
	if last := take.lastFinal; last.ID != "" {
		if last.ID == seg.ID && last.StartMS == seg.StartMS && last.EndMS == seg.EndMS && last.RawText == seg.RawText {
			return false, nil
		}
		if last.ID == seg.ID || last.EndMS > seg.EndMS || last.StartMS > seg.StartMS {
			return false, errors.New("unexpected ordering of live ASR sentence finals")
		}
	}
	take.lastFinal = seg
	// A stalled spool cannot pin a complete lecture in memory. Any audio
	// whose finals have expired must use durable ASR, never an empty plan.
	const window = 2048
	if len(take.finals) >= window {
		take.fallbackThrough = max(take.fallbackThrough, take.finals[0].EndMS)
		take.finals[0] = repo.TranscriptSegment{}
		take.finals = take.finals[1:]
	}
	if take.translator != nil {
		if len(take.translationOrder) >= window {
			delete(take.translations, take.translationOrder[0])
			take.translationOrder[0] = ""
			take.translationOrder = take.translationOrder[1:]
		}
		take.translationOrder = append(take.translationOrder, seg.ID)
		take.translations[seg.ID] = cachedTranslation{revision: revision, pending: true}
	}
	take.finals = append(take.finals, seg)
	take.stable = max(take.stable, seg.EndMS)
	return true, nil
}

func (a *liveASRRegistry) isActive(lectureID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, existing := range a.takes {
		if existing.lectureID == lectureID && existing.active {
			return true
		}
	}
	return false
}

func (a *liveASRRegistry) plan(chunk repo.AudioChunk, previousThrough int64) liveASRChunkPlan {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, take := range a.takes {
		if take.lectureID != chunk.LectureID || chunk.CaptureID != "" && take.captureID != chunk.CaptureID || take.start > chunk.StartMS+2 || take.fallbackThrough > chunk.StartMS ||
			(!take.active && time.Since(take.lastActive) > 2*time.Minute) {
			continue
		}
		if take.stable+2 < chunk.EndMS {
			if take.active && chunk.StartMS <= take.start+take.bytesSent/livePCMBytesPerMS+1000 {
				created, _ := time.Parse(time.RFC3339, chunk.CreatedAt)
				if created.IsZero() || time.Since(created) < 60*time.Second {
					return liveASRChunkPlan{wait: true}
				}
			}
			continue
		}
		plan := liveASRChunkPlan{take: take, ready: true, guard: take.guard, provider: take.provider, done: take.done}
		for _, seg := range take.finals {
			if seg.EndMS <= chunk.StartMS || seg.EndMS <= previousThrough {
				continue
			}
			if seg.StartMS >= chunk.EndMS {
				break
			}
			if seg.StartMS < chunk.StartMS || (previousThrough > chunk.StartMS && seg.StartMS < previousThrough) {
				// A prior chunk used a different recognition attempt. Use the batch
				// path for this edge so the part beyond the boundary is recoverable.
				return liveASRChunkPlan{}
			}
			seg.ChunkID = chunk.ID
			plan.segments = append(plan.segments, seg)
		}
		return plan
	}
	return liveASRChunkPlan{}
}

func (s *Server) completeLiveASRChunk(ctx context.Context, chunk repo.AudioChunk, through int64) (asr.TranscribeResult, []repo.TranscriptSegment, bool, error) {
	plan := s.liveASR.plan(chunk, through)
	if plan.wait {
		return asr.TranscribeResult{Mode: "queued"}, nil, true, nil
	}
	if !plan.ready {
		return asr.TranscribeResult{}, nil, false, nil
	}
	for _, seg := range plan.segments {
		if seg.EndMS <= chunk.EndMS {
			continue
		}
		// Keep a sentence attached to the file containing its start, but publish
		// it only once all the audio underneath it is safe, including its tail.
		covered, err := s.deps.Repo.HasAudioThrough(ctx, chunk, seg.EndMS)
		if err != nil {
			return asr.TranscribeResult{}, nil, true, err
		}
		if !covered {
			if s.liveASR.isActive(chunk.LectureID) {
				return asr.TranscribeResult{Mode: "queued"}, nil, true, nil
			}
			// Normal stop and spooling are independent. The final file may still be
			// on its way, including after the upstream socket has already drained.
			created, _ := time.Parse(time.RFC3339, chunk.CreatedAt)
			if time.Since(created) < 15*time.Second {
				return asr.TranscribeResult{Mode: "queued"}, nil, true, nil
			}
			return asr.TranscribeResult{}, nil, false, nil
		}
	}
	guard := plan.guard
	if chunk.TranslationPending {
		rev := s.deps.Vault.ChatRevision()
		for i, seg := range plan.segments {
			if cached := s.liveASR.translation(seg.ID, rev); cached.text != "" {
				plan.segments[i].ZhTranslation = cached.text
				guard = func(commit func() error) error { return s.deps.Vault.GuardLive(plan.done, &rev, commit) }
			}
		}
	}
	inserted, err := s.deps.Repo.CompleteAudioChunkGuarded(ctx, chunk, plan.segments, guard)
	if errors.Is(err, secrets.ErrChatCredentialsChanged) {
		// The ASR snapshot can still be valid. Retry the atomic write without the stale text.
		for i := range plan.segments {
			plan.segments[i].ZhTranslation = ""
		}
		inserted, err = s.deps.Repo.CompleteAudioChunkGuarded(ctx, chunk, plan.segments, plan.guard)
	}
	if errors.Is(err, secrets.ErrBailianASRCredentialsChanged) || errors.Is(err, secrets.ErrASRCredentialsChanged) {
		return asr.TranscribeResult{}, nil, false, nil
	}
	if err != nil {
		return asr.TranscribeResult{}, nil, true, err
	}
	s.liveASR.committed(plan, chunk, through)
	for _, seg := range inserted {
		s.deps.Hub.Publish("segment", seg)
	}
	res := asr.TranscribeResult{Mode: plan.provider + "_realtime"}
	s.updateAudioSession(ctx, chunk, res)
	return res, inserted, true, nil
}

// Only the recorder's canonical PCM WAV needs trimming. A falling-back chunk
// may start inside a finalized streaming sentence attached to an earlier file.
// Give its unrecognized suffix to the batch engine and keep the original intact.
func fileAfterLiveSentence(chunk repo.AudioChunk, through int64) (string, error) {
	data, err := os.ReadFile(chunk.FilePath)
	if err != nil {
		return "", err
	}
	if len(data) < 44 || string(data[:4]) != "RIFF" || string(data[8:16]) != "WAVEfmt " ||
		binary.LittleEndian.Uint32(data[16:20]) != 16 || binary.LittleEndian.Uint32(data[20:24]) != 0x00010001 ||
		binary.LittleEndian.Uint32(data[24:28]) != 16000 || binary.LittleEndian.Uint16(data[34:36]) != 16 || string(data[36:40]) != "data" {
		return "", errors.New("live recording is not canonical PCM WAV")
	}
	pos := (through - chunk.StartMS) * livePCMBytesPerMS
	if pos < 0 || pos >= int64(len(data)-44) {
		return "", errors.New("live recording suffix is outside the audio payload")
	}
	copy(data[44:], data[44+pos:])
	data = data[:int64(len(data))-pos]
	binary.LittleEndian.PutUint32(data[4:8], uint32(len(data)-8))
	binary.LittleEndian.PutUint32(data[40:44], uint32(len(data)-44))
	f, err := os.CreateTemp("", "lecture-lens-asr-*.wav")
	if err != nil {
		return "", err
	}
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// Only prune committed ranges. Retain a sentence crossing the WAV boundary
// until the next file has acknowledged its tail. An earlier missing chunk
// cannot be inferred from the arrival of a later file.
func (a *liveASRRegistry) committed(plan liveASRChunkPlan, chunk repo.AudioChunk, through int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := plan.take
	if t == nil {
		return
	}
	for _, seg := range plan.segments {
		if seg.ZhTranslation != "" || !chunk.TranslationPending {
			delete(t.translations, seg.ID)
		}
	}
	t.finals = slices.DeleteFunc(t.finals, func(seg repo.TranscriptSegment) bool {
		if seg.StartMS < chunk.StartMS {
			return seg.EndMS > chunk.StartMS && seg.EndMS <= through
		}
		return seg.EndMS <= chunk.EndMS
	})
}

func (a *liveASRRegistry) forgetTranslations(updated map[string]bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, take := range a.takes {
		for id, ok := range updated {
			if ok {
				delete(take.translations, id)
			}
		}
	}
}
