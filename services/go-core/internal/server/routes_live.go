package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func (s *Server) registerLiveRoutes() {
	s.mux.HandleFunc("GET /api/v1/live/stream", s.requireAuth(s.handleLiveStream))
	s.mux.HandleFunc("GET /api/v1/live/session", s.requireAuth(s.handleGetLiveSession))
	s.mux.HandleFunc("POST /api/v1/lectures/{id}/live/start", s.requireAuth(s.handleLiveStart))
	s.mux.HandleFunc("POST /api/v1/lectures/{id}/live/stop", s.requireAuth(s.handleLiveStop))
	s.mux.HandleFunc("POST /api/v1/lectures/{id}/audio-chunks", s.requireAuth(s.handleUploadAudioChunk))
	s.mux.HandleFunc("GET /api/v1/lectures/{id}/transcripts", s.requireAuth(s.handleListTranscripts))
	s.mux.HandleFunc("POST /api/v1/lectures/{id}/reprocess-offline", s.requireAuth(s.handleReprocessOffline))

	s.mux.HandleFunc("POST /api/v1/lectures/{id}/import-transcript", s.requireAuth(s.handleImportTranscript))
	s.mux.HandleFunc("POST /api/v1/lectures/{id}/import-audio", s.requireAuth(s.handleImportAudio))
	s.mux.HandleFunc("GET /api/v1/lectures/{id}/audio/{chunkId}", s.requireAuth(s.handleStreamAudioChunk))
	s.mux.HandleFunc("GET /api/v1/courses/{courseId}/glossary", s.requireAuth(s.handleListGlossary))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/glossary", s.requireAuth(s.handleUpsertGlossary))
}

func (s *Server) mediaDir(lectureID string) string {
	base := s.deps.DataDir
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "media", filepath.Base(lectureID))
}

func (s *Server) handleGetLiveSession(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.deps.Hub.Session())
}

func (s *Server) handleLiveStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "stream_unsupported", "当前连接不支持实时流推送。")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, unsub := s.deps.Hub.Subscribe()
	defer unsub()

	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case msg, open := <-ch:
			if !open {
				return
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", msg)
			flusher.Flush()
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) handleLiveStart(w http.ResponseWriter, r *http.Request) {
	lec, err := s.deps.Repo.GetLecture(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if err := s.deps.Repo.UpdateLectureState(r.Context(), lec.ID, "recording", lec.DurationMS); err != nil {
		writeRepoError(w, err)
		return
	}
	snap := s.deps.Hub.UpdateSession(func(st *LiveSessionState) {
		st.Active = true
		st.LectureID = lec.ID
		st.CourseID = lec.CourseID
		st.LectureTitle = lec.Title
		st.ElapsedMS = lec.DurationMS
		st.Notice = ""
	})
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleLiveStop(w http.ResponseWriter, r *http.Request) {
	lec, err := s.deps.Repo.GetLecture(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	var body struct {
		DurationMS int64 `json:"duration_ms"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body)
	dur := max(lec.DurationMS, body.DurationMS)
	if err := s.deps.Repo.UpdateLectureState(r.Context(), lec.ID, "recorded", dur); err != nil {
		writeRepoError(w, err)
		return
	}
	snap := s.deps.Hub.UpdateSession(func(st *LiveSessionState) {
		if st.LectureID == lec.ID {
			st.Active = false
			st.ElapsedMS = dur
		}
	})
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleUploadAudioChunk(w http.ResponseWriter, r *http.Request) {
	lec, err := s.deps.Repo.GetLecture(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024*1024)
	if err := r.ParseMultipartForm(16 * 1024 * 1024); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_multipart", "音频分片表单无效或超出 16MB 限制。")
		return
	}
	seqIndex, err1 := strconv.Atoi(r.FormValue("seq_index"))
	startMS, err2 := strconv.ParseInt(r.FormValue("start_ms"), 10, 64)
	endMS, err3 := strconv.ParseInt(r.FormValue("end_ms"), 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || seqIndex < 0 || startMS < 0 || endMS < startMS {
		writeError(w, http.StatusBadRequest, "invalid_chunk_meta", "分片序号或时间戳无效。")
		return
	}
	file, _, err := r.FormFile("audio")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing_audio", "缺少音频分片文件。")
		return
	}
	defer file.Close()

	rawBytes, err := io.ReadAll(io.LimitReader(file, 16*1024*1024))
	if err != nil || len(rawBytes) < 12 {
		writeError(w, http.StatusBadRequest, "invalid_audio", "音频分片内容损坏或过短。")
		return
	}
	ext, mime, ok := asr.DetectAudioContentType(rawBytes)
	if !ok {
		writeError(w, http.StatusBadRequest, "unsupported_audio_format", "仅支持 WAV / WebM / MP3 / M4A / OGG / FLAC 音频格式。")
		return
	}

	// Step 1 (Crash-safe vault): Persist audio atomically on disk + SQLite BEFORE calling ASR.
	filePath, sumHex, err := writeAtomicAudioFile(s.mediaDir(lec.ID), fmt.Sprintf("chunk-%05d%s", seqIndex, ext), rawBytes)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "media_write_failed", "本地音频保险箱写入失败。")
		return
	}
	chunk, err := s.deps.Repo.UpsertAudioChunk(r.Context(), repo.AudioChunk{
		LectureID: lec.ID, SeqIndex: seqIndex, StartMS: startMS, EndMS: endMS,
		FilePath: filePath, ASRStatus: "saved", SHA256: sumHex,
	})
	if err != nil {
		writeRepoError(w, err)
		return
	}

	// Step 2: Hybrid ASR -> persist segments + translate -> broadcast to Main & Floating Overlay.
	translateEnabled := r.FormValue("translate") != "false"
	res, segments := s.processAudioChunk(r.Context(), lec, chunk, mime, translateEnabled)
	writeJSON(w, http.StatusOK, map[string]any{
		"chunk":           chunk,
		"asr_mode":        res.Mode,
		"fallback_notice": res.FallbackNotice,
		"segments":        segments,
	})
}

func (s *Server) processAudioChunk(ctx context.Context, lec repo.Lecture, chunk repo.AudioChunk, mime string, translate bool) (asr.TranscribeResult, []repo.TranscriptSegment) {
	glossary, _ := s.deps.Repo.ListCourseGlossary(ctx, lec.CourseID)
	keyterms := make([]string, 0, len(glossary))
	for _, g := range glossary {
		keyterms = append(keyterms, g.TermEn)
	}
	cloudKey, _ := s.deps.Vault.Get(secrets.ProviderCloudASR)
	res := s.deps.ASR.TranscribeChunk(ctx, asr.TranscribeRequest{
		LectureID: lec.ID, CourseID: lec.CourseID, AudioPath: chunk.FilePath,
		MimeType: mime, StartMS: chunk.StartMS, EndMS: chunk.EndMS,
		Keyterms: keyterms, CloudAPIKey: cloudKey,
	})

	if res.Mode == "offline_queued" {
		_ = s.deps.Repo.UpdateAudioChunkStatus(ctx, chunk.ID, "pending_offline")
		s.deps.Hub.UpdateSession(func(st *LiveSessionState) {
			st.ASRMode = res.Mode
			st.ElapsedMS = max(st.ElapsedMS, chunk.EndMS)
			st.PendingOffline++
			st.Notice = res.FallbackNotice
		})
		return res, []repo.TranscriptSegment{}
	}

	_ = s.deps.Repo.UpdateAudioChunkStatus(ctx, chunk.ID, "done")
	prevSegs, _ := s.deps.Repo.ListRecentSegments(ctx, lec.ID, 3)
	toInsert := make([]repo.TranscriptSegment, 0, len(res.Utterances))
	for _, u := range res.Utterances {
		toInsert = append(toInsert, repo.TranscriptSegment{
			ChunkID: chunk.ID, StartMS: u.StartMS, EndMS: u.EndMS, RawText: u.Text,
		})
	}
	inserted, err := s.deps.Repo.InsertTranscriptSegments(ctx, lec.ID, toInsert)
	if err != nil {
		return res, []repo.TranscriptSegment{}
	}
	for _, seg := range inserted {
		s.deps.Hub.Publish("segment", seg)
	}
	if translate && len(inserted) > 0 {
		s.translateAndBroadcast(ctx, lec, glossary, prevSegs, inserted)
	}
	s.deps.Hub.UpdateSession(func(st *LiveSessionState) {
		st.ASRMode = res.Mode
		st.ElapsedMS = max(st.ElapsedMS, chunk.EndMS)
		st.Notice = res.FallbackNotice
	})
	return res, inserted
}

func (s *Server) translateAndBroadcast(ctx context.Context, lec repo.Lecture, glossary []repo.GlossaryTerm, prevSegs []repo.TranscriptSegment, segments []repo.TranscriptSegment) {
	dsKey, ok := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	if !ok || strings.TrimSpace(dsKey) == "" {
		return
	}
	prevCtx := make([]string, 0, len(prevSegs))
	for _, p := range prevSegs {
		prevCtx = append(prevCtx, p.RawText)
	}
	items := make([]llm.TranslationItem, 0, len(segments))
	for _, seg := range segments {
		items = append(items, llm.TranslationItem{ID: seg.ID, Text: seg.RawText})
	}
	translated, err := s.deps.DeepSeek.TranslateSegments(ctx, dsKey, "", lec.Title, lec.CourseID, lec.ID, glossary, prevCtx, items)
	if err != nil || len(translated) == 0 {
		return
	}
	_ = s.deps.Repo.UpdateSegmentTranslations(ctx, translated)
	for i := range segments {
		if zh, ok := translated[segments[i].ID]; ok {
			segments[i].ZhTranslation = zh
			s.deps.Hub.Publish("segment", segments[i])
		}
	}
}

func writeAtomicAudioFile(dir, fileName string, data []byte) (string, string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	target := filepath.Join(dir, fileName)
	tmp := target + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", "", err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return "", "", err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return "", "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return "", "", err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return "", "", err
	}
	sum := sha256.Sum256(data)
	return target, hex.EncodeToString(sum[:]), nil
}
