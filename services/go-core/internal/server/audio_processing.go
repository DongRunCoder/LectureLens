package server

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

const audioProcessingBatch = 32

var audioRetryBackoff = [...]time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute, 5 * time.Minute}

// RunAudioProcessing runs until shutdown. SQLite is the durable queue; notifications
// only wake scans and their loss cannot lose an acknowledged chunk.
func (s *Server) RunAudioProcessing(ctx context.Context) {
	if s.deps.Repo == nil {
		return
	}
	translationDone := make(chan struct{})
	fileDeletionDone := make(chan struct{})
	go func() {
		defer close(fileDeletionDone)
		s.runFileDeletionRecovery(ctx)
	}()
	defer func() { <-fileDeletionDone }()
	go func() {
		defer close(translationDone)
		s.runAudioTranslations(ctx)
	}()
	defer func() { <-translationDone }()
	notifyAudioWorker(s.audioRecover)
	notifyAudioWorker(s.translationAvailable)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.audioRecover:
			_ = s.deps.Repo.QueueOfflineAudioChunks(ctx)
		case <-s.audioAvailable:
		case <-ticker.C:
		}
		chunks, err := s.deps.Repo.ListQueuedAudioChunks(ctx, time.Now().UnixMilli(), audioProcessingBatch)
		if err != nil {
			continue
		}
		completed := 0
		for _, chunk := range chunks {
			if ctx.Err() != nil {
				return
			}
			res, _, err := s.processAudioChunk(ctx, chunk)
			if err != nil || res.Mode == "queued" {
				continue
			}
			completed++
			if chunk.TranslationPending && res.Mode != "offline_queued" {
				notifyAudioWorker(s.translationAvailable)
			}
		}
		if completed > 0 && len(chunks) == audioProcessingBatch {
			notifyAudioWorker(s.audioAvailable)
		}
	}
}

func notifyAudioWorker(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// RetryOfflineAudio wakes persisted audio when the local ASR worker returns.
func (s *Server) RetryOfflineAudio() {
	if s.localASRStatus().Ready {
		notifyAudioWorker(s.audioRecover)
	}
}

func (s *Server) claimAudioWork(key string) bool {
	s.audioClaimsMu.Lock()
	defer s.audioClaimsMu.Unlock()
	if s.audioClaims[key] {
		return false
	}
	s.audioClaims[key] = true
	return true
}

func (s *Server) releaseAudioWork(key string) {
	s.audioClaimsMu.Lock()
	defer s.audioClaimsMu.Unlock()
	delete(s.audioClaims, key)
}

func (s *Server) processAudioChunk(ctx context.Context, candidate repo.AudioChunk) (asr.TranscribeResult, []repo.TranscriptSegment, error) {
	if !s.claimAudioWork(candidate.ID) {
		return asr.TranscribeResult{Mode: "queued"}, []repo.TranscriptSegment{}, nil
	}
	defer s.releaseAudioWork(candidate.ID)
	chunk, err := s.deps.Repo.GetAudioChunk(ctx, candidate.LectureID, candidate.ID)
	if err != nil {
		return asr.TranscribeResult{}, nil, err
	}
	due := chunk.ASRRetryAtMS != 0 && chunk.ASRRetryAtMS <= time.Now().UnixMilli()
	if chunk.ASRStatus != "saved" && !(chunk.ASRStatus == "pending_offline" && due) {
		return asr.TranscribeResult{Mode: audioAcknowledgementMode(chunk)}, []repo.TranscriptSegment{}, nil
	}
	lec, err := s.deps.Repo.GetLecture(ctx, chunk.LectureID)
	if err != nil {
		return asr.TranscribeResult{}, nil, err
	}
	segments, err := s.deps.Repo.ListChunkTranscriptSegments(ctx, chunk.ID)
	if err != nil {
		return asr.TranscribeResult{}, nil, err
	}
	if len(segments) > 0 {
		// An older build could leave a chunk unfinished despite already having segments.
		_, err := s.deps.Repo.CompleteAudioChunk(ctx, chunk, nil)
		if err == nil {
			s.updateAudioSession(ctx, chunk, asr.TranscribeResult{})
		}
		return asr.TranscribeResult{Mode: "done"}, segments, err
	}
	through, err := s.deps.Repo.PriorAudioSentenceEnd(ctx, chunk)
	if err != nil {
		return asr.TranscribeResult{}, nil, err
	}
	if streamed, rows, handled, err := s.completeLiveASRChunk(ctx, chunk, through); handled {
		return streamed, rows, err
	}
	if through >= chunk.EndMS && through > chunk.StartMS {
		rows, err := s.deps.Repo.CompleteAudioChunk(ctx, chunk, nil)
		return asr.TranscribeResult{Mode: "done"}, rows, err
	}
	res := asr.TranscribeResult{Mode: "offline_queued", FallbackNotice: "本地音频分片暂不可读，暂未转写。"}
	var correct func(string) string
	var cloudGuard func(func() error) error
	if mime := audioFileMIME(chunk.FilePath); mime != "" {
		path := chunk.FilePath
		if through > chunk.StartMS {
			path, err = fileAfterLiveSentence(chunk, through)
			if err != nil {
				return asr.TranscribeResult{}, nil, err
			}
			defer os.Remove(path)
		}
		glossary, err := s.deps.Repo.ASRGlossary(ctx, lec.CourseID)
		if err != nil {
			return asr.TranscribeResult{}, nil, err
		}
		keyterms := make([]string, 0, len(glossary))
		for _, term := range glossary {
			keyterms = append(keyterms, term.TermEn)
		}
		var cloudKey string
		private, err := s.deps.Repo.LocalASROnly(ctx, lec.ID, chunk.StartMS, chunk.EndMS)
		if err != nil {
			return asr.TranscribeResult{}, nil, err
		}
		if !private && !chunk.AudioLocalOnly {
			cloudKey, cloudGuard = s.deps.Vault.CaptureCloudASRCredential()
		}
		st := s.localASRStatus()
		res = s.deps.ASR.TranscribeChunk(ctx, asr.TranscribeRequest{
			Language: st.Language, ModelID: st.Effective, SkipLocal: s.deps.Worker != nil && !st.Ready,
			LectureID: lec.ID, CourseID: lec.CourseID, AudioPath: path,
			MimeType: mime, StartMS: max(chunk.StartMS, through), EndMS: chunk.EndMS,
			Keyterms: keyterms, CloudAPIKey: cloudKey,
		})
		correct = glossaryCorrection(glossary)
	}
	if ctx.Err() != nil {
		return res, nil, ctx.Err()
	}
	if res.Mode == "offline_queued" {
		var attempts int
		var retryAt int64
		if res.Retryable {
			attempts = max(0, chunk.ASRAttempts)
			if attempts < len(audioRetryBackoff) {
				retryAt = time.Now().Add(audioRetryBackoff[attempts]).UnixMilli()
				res.FallbackNotice = "转写服务暂时不可用，已保存进度并安排自动重试。"
			}
			attempts++
		}
		if err := s.deps.Repo.DeferAudioChunk(ctx, chunk, attempts, retryAt); err != nil {
			return res, nil, err
		}
		s.updateAudioSession(ctx, chunk, res)
		return res, []repo.TranscriptSegment{}, nil
	}
	toInsert := make([]repo.TranscriptSegment, 0, len(res.Utterances))
	for _, u := range res.Utterances {
		fixed := ""
		if correct != nil {
			if text := correct(u.Text); text != u.Text && len([]rune(text)) <= 4000 {
				fixed = text
			}
		}
		toInsert = append(toInsert, repo.TranscriptSegment{RepairedText: fixed,
			ChunkID: chunk.ID, StartMS: u.StartMS, EndMS: u.EndMS, RawText: u.Text,
		})
	}
	if res.Mode != "cloud" {
		cloudGuard = nil
	}
	inserted, err := s.deps.Repo.CompleteAudioChunkGuarded(ctx, chunk, toInsert, cloudGuard)
	if errors.Is(err, secrets.ErrASRCredentialsChanged) {
		notifyAudioWorker(s.audioAvailable)
		return asr.TranscribeResult{Mode: "queued", FallbackNotice: "云端转写配置已变更，将使用当前设置重新处理。"}, []repo.TranscriptSegment{}, nil
	}
	if err != nil {
		return res, nil, err
	}
	for _, seg := range inserted {
		s.deps.Hub.Publish("segment", seg)
	}
	s.updateAudioSession(ctx, chunk, res)
	return res, inserted, nil
}

func audioFileMIME(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var header [12]byte
	if _, err := io.ReadFull(f, header[:]); err != nil {
		return ""
	}
	_, mime, _ := asr.DetectAudioContentType(header[:])
	return mime
}

func (s *Server) updateAudioSession(ctx context.Context, chunk repo.AudioChunk, res asr.TranscribeResult) {
	pending, err := s.deps.Repo.CountOfflineAudioChunks(ctx, chunk.LectureID)
	if err == nil {
		s.deps.Hub.Publish("audio_processing", map[string]any{
			"lecture_id": chunk.LectureID, "pending_offline": pending, "asr_mode": res.Mode, "notice": res.FallbackNotice, "retryable": res.Retryable,
		})
	}
	s.deps.Hub.UpdateSession(func(st *LiveSessionState) {
		if st.LectureID != chunk.LectureID {
			return
		}
		if res.Mode != "" {
			st.ASRMode = res.Mode
			st.Notice = res.FallbackNotice
		}
		st.ElapsedMS = max(st.ElapsedMS, chunk.EndMS)
		if err == nil {
			st.PendingOffline = pending
		}
	})
}

func (s *Server) runAudioTranslations(ctx context.Context) {
	retry := time.NewTicker(30 * time.Second)
	defer retry.Stop()
	retryAfter := make(map[string]time.Time)
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.translationAvailable:
		case <-retry.C:
		}

		chunks, err := s.deps.Repo.ListAudioTranslationQueue(ctx)
		if err != nil {
			continue
		}
		now := time.Now()
		for id, after := range retryAfter {
			if !now.Before(after) {
				delete(retryAfter, id)
			}
		}
		for _, chunk := range chunks {
			if ctx.Err() != nil {
				return
			}
			if _, waiting := retryAfter[chunk.ID]; waiting {
				continue
			}
			if !s.translateAudioChunk(ctx, chunk) {
				retryAfter[chunk.ID] = time.Now().Add(time.Minute)
			}
		}
	}
}

func (s *Server) translateAudioChunk(ctx context.Context, chunk repo.AudioChunk) bool {
	if !s.claimAudioWork(chunk.ID + ":translate") {
		return false
	}
	defer s.releaseAudioWork(chunk.ID + ":translate")
	rev := s.deps.Vault.ChatRevision()
	key, ok := s.resolveChatKey()
	lec, err := s.deps.Repo.GetLecture(ctx, chunk.LectureID)
	if err != nil {
		return false
	}
	segments, err := s.deps.Repo.ListChunkTranscriptSegments(ctx, chunk.ID)
	if err != nil {
		return false
	}
	translations := make(map[string]string)
	waiting := false
	items := make([]llm.TranslationItem, 0, len(segments))
	for _, seg := range segments {
		if seg.ZhTranslation == "" && !seg.IsUserVerified {
			cached := s.liveASR.translation(seg.ID, rev)
			if cached.pending {
				waiting = true
				continue
			}
			if cached.text != "" {
				translations[seg.ID] = cached.text
				continue
			}
			text := seg.RawText
			if seg.RepairedText != "" {
				text = seg.RepairedText
			}
			items = append(items, llm.TranslationItem{ID: seg.ID, Text: text})
		}
	}
	if len(items) > 0 && ok {
		glossary, _ := s.deps.Repo.ListCourseGlossary(ctx, lec.CourseID)
		prev, _ := s.deps.Repo.ListSegmentsBefore(ctx, lec.ID, segments[0].StartMS, 3)
		previousText := make([]string, 0, len(prev))
		for _, seg := range prev {
			previousText = append(previousText, seg.RawText)
		}
		fresh, err := s.deps.DeepSeek.TranslateSegments(ctx, key, "", lec.Title, lec.CourseID, lec.ID, glossary, previousText, items)
		if err == nil {
			for _, item := range items {
				if zh := fresh[item.ID]; zh != "" {
					translations[item.ID] = zh
				}
			}
		}
	}
	if len(translations) == 0 && (len(items) > 0 || waiting) {
		return waiting || !ok
	}
	updated, pending, err := s.deps.Repo.CompleteAudioTranslationGuarded(ctx, chunk.ID, translations, func(commit func() error) error { return s.deps.Vault.GuardChat(rev, commit) })
	if err != nil {
		return false
	}
	s.liveASR.forgetTranslations(updated)
	if len(updated) == 0 {
		return !pending || waiting || !ok
	}
	segments, err = s.deps.Repo.ListChunkTranscriptSegments(ctx, chunk.ID)
	if err != nil {
		return !pending || waiting || !ok
	}
	for _, seg := range segments {
		if updated[seg.ID] {
			s.deps.Hub.Publish("segment", seg)
		}
	}
	return !pending || waiting || !ok
}
