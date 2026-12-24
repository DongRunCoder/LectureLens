package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/fsatomic"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func (s *Server) registerLiveRoutes() {
	s.mux.HandleFunc("GET /api/v1/live/stream", s.requireAuth(s.handleLiveStream))
	s.mux.HandleFunc("GET /api/v1/live/session", s.requireAuth(s.handleGetLiveSession))
	s.mux.HandleFunc("GET /api/v1/lectures/{id}/live/asr", s.handleLiveASR)
	s.mux.HandleFunc("POST /api/v1/lectures/{id}/live/start", s.requireAuth(s.handleLiveStart))
	for _, action := range []string{"pause", "resume", "stop"} {
		s.mux.HandleFunc("POST /api/v1/lectures/{id}/live/"+action, s.requireAuth(s.handleLiveControl))
	}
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
	state := s.deps.Hub.Session()
	credentials, _ := s.deps.Vault.CaptureBailianASRCredentials()
	state.BailianASRConfigured = credentials.Configured()
	writeJSON(w, http.StatusOK, state)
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

	ch, unsub := s.deps.Hub.SubscribeFrom(r.Header.Get("Last-Event-ID"))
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
			var cursor struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(msg, &cursor) != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "data: %s\nid: %s\n\n", msg, cursor.ID); err != nil {
				return
			}
			flusher.Flush()
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

type captureCommandBody struct {
	CaptureID  string `json:"capture_id"`
	Local      *bool  `json:"audio_local_only"`
	Provider   string `json:"provider"`
	Paused     bool   `json:"paused"`
	DurationMS int64  `json:"duration_ms"`
}

func readCaptureCommand(w http.ResponseWriter, r *http.Request) (body captureCommandBody, ok bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil || len(raw) > 0 && json.Unmarshal(raw, &body) != nil || body.DurationMS < 0 {
		writeError(w, 400, "invalid_capture", "录音请求参数无效。")
		return
	}
	switch body.Provider {
	case "local_vad", "auto", "deepgram", "bailian":
		local := body.Provider == "local_vad" || body.Local != nil && *body.Local
		body.Local = &local
	case "":
	default:
		writeError(w, 400, "invalid_provider", "不支持的录音服务。")
		return
	}
	return body, true
}

func (s *Server) handleLiveStart(w http.ResponseWriter, r *http.Request) {
	s.audioSessionMu.Lock()
	defer s.audioSessionMu.Unlock()
	s.storageFilesMu.Lock()
	defer s.storageFilesMu.Unlock()
	lec, err := s.deps.Repo.GetLecture(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if session := s.deps.Hub.Session(); session.Active && session.LectureID != lec.ID {
		writeError(w, http.StatusConflict, "live_session_active", "已有其他课时正在录制，请先结束当前录制。")
		return
	}
	body, ok := readCaptureCommand(w, r)
	if !ok {
		return
	}
	if session := s.deps.Hub.Session(); session.Active {
		if body.CaptureID != "" && body.CaptureID != session.CaptureID || body.Local != nil && *body.Local != session.AudioLocalOnly {
			writeError(w, 409, "capture_conflict", "录音代次或音频偏好发生变化。")
			return
		}
		writeJSON(w, 200, session)
		return
	}
	if err := s.recoverRecordedAudio(r.Context(), lec.ID); err != nil {
		writeError(w, http.StatusConflict, "recording_recovery_pending", "仍有本地录音分片未能恢复。原始暂存已保留，请暂缓续录。")
		return
	}
	lec, err = s.deps.Repo.GetLecture(r.Context(), lec.ID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if lec.Status != "recording" {
		if err := s.correctLegacyAudioTimeline(r.Context(), lec); err != nil {
			writeRepoError(w, err)
			return
		}
		lec, err = s.deps.Repo.GetLecture(r.Context(), lec.ID)
		if err != nil {
			writeRepoError(w, err)
			return
		}
	}
	nextSeq, err := s.deps.Repo.NextAudioChunkIndex(r.Context(), lec.ID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	pending, err := s.deps.Repo.CountOfflineAudioChunks(r.Context(), lec.ID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	capture, err := s.deps.Repo.BeginCapture(r.Context(), lec.ID, body.CaptureID, body.Local, body.Paused)
	if errors.Is(err, repo.ErrJobConflict) {
		writeError(w, 409, "capture_conflict", "录音代次不可用。")
		return
	}
	if err != nil {
		writeRepoError(w, err)
		return
	}
	credentials, _ := s.deps.Vault.CaptureBailianASRCredentials()
	snap := s.deps.Hub.UpdateSession(func(st *LiveSessionState) {
		st.Active = true
		st.AudioLocalOnly = capture.Local
		st.TextCloudAllowed = true
		st.CaptureID = capture.ID
		st.Paused = capture.Paused
		st.LectureID = lec.ID
		st.CourseID = lec.CourseID
		st.LectureTitle = lec.Title
		st.ElapsedMS = max(lec.DurationMS, capture.ThroughMS)
		st.NextSeqIndex = nextSeq
		st.PendingOffline = pending
		st.ASRMode = ""
		st.BailianASRConfigured = credentials.Configured()
		st.Notice = ""
	})
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleLiveControl(w http.ResponseWriter, r *http.Request) {
	body, ok := readCaptureCommand(w, r)
	if !ok {
		return
	}
	s.audioSessionMu.Lock()
	defer s.audioSessionMu.Unlock()
	s.storageFilesMu.Lock()
	defer s.storageFilesMu.Unlock()
	session := s.deps.Hub.Session()
	if body.CaptureID != "" && session.CaptureID != body.CaptureID {
		writeError(w, 409, "capture_conflict", "录音代次不一致。")
		return
	}
	action := filepath.Base(r.URL.Path)
	if !session.Active || session.LectureID != r.PathValue("id") || action == "pause" && session.Paused || action == "resume" && !session.Paused {
		writeJSON(w, 200, session)
		return
	}
	lec, err := s.deps.Repo.GetLecture(r.Context(), session.LectureID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	state := map[string]string{"pause": "paused", "resume": "active", "stop": "stopped"}[action]
	through := max(lec.DurationMS, session.ElapsedMS)
	if !session.Paused {
		through = max(through, body.DurationMS)
	}
	if session.CaptureID == "" && action == "stop" {
		err = s.deps.Repo.UpdateLectureState(r.Context(), lec.ID, "recorded", through)
	} else {
		err = s.deps.Repo.TransitionCapture(r.Context(), lec.ID, session.CaptureID, state, through)
	}
	if err != nil {
		writeRepoError(w, err)
		return
	}
	snap := s.deps.Hub.UpdateSession(func(st *LiveSessionState) {
		st.Active = action != "stop"
		st.Paused = action == "pause"
		st.ElapsedMS = max(st.ElapsedMS, through)
		st.ASRMode = ""
	})
	if action != "resume" {
		s.liveASR.interrupt(session)
	}
	writeJSON(w, 200, snap)
}

func (s *Server) handleUploadAudioChunk(w http.ResponseWriter, r *http.Request) {
	lec, err := s.deps.Repo.GetLecture(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRecordingChunkBytes)
	if err := r.ParseMultipartForm(maxRecordingChunkBytes); err != nil {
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

	rawBytes, err := io.ReadAll(io.LimitReader(file, maxRecordingChunkBytes))
	if err != nil || len(rawBytes) < 12 {
		writeError(w, http.StatusBadRequest, "invalid_audio", "音频分片内容损坏或过短。")
		return
	}
	ext, _, ok := asr.DetectAudioContentType(rawBytes)
	if !ok {
		writeError(w, http.StatusBadRequest, "unsupported_audio_format", "仅支持 WAV / WebM / MP3 / M4A / OGG / FLAC 音频格式。")
		return
	}

	local := r.FormValue("audio_local_only")
	if local != "" && local != "true" && local != "false" {
		writeError(w, 400, "invalid_capture", "音频偏好无效。")
		return
	}
	chunk, err := s.persistAudioChunk(r.Context(), repo.AudioChunk{
		CaptureID: r.FormValue("capture_id"), AudioLocalOnly: local == "true",
		LectureID: lec.ID, SeqIndex: seqIndex, StartMS: startMS, EndMS: endMS,
		TranslationPending: r.FormValue("translate") != "false",
	}, ext, rawBytes)
	if err != nil {
		writeAudioStorageError(w, err)
		return
	}
	s.deps.Hub.UpdateSession(func(st *LiveSessionState) {
		if st.LectureID == lec.ID && (chunk.CaptureID == "" || chunk.CaptureID == st.CaptureID) {
			st.ElapsedMS = max(st.ElapsedMS, chunk.EndMS)
			st.NextSeqIndex = max(st.NextSeqIndex, chunk.SeqIndex+1)
		}
	})
	if chunk.ASRStatus == "saved" {
		notifyAudioWorker(s.audioAvailable)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"chunk": chunk, "asr_mode": audioAcknowledgementMode(chunk), "segments": []repo.TranscriptSegment{},
	})
}

func audioAcknowledgementMode(chunk repo.AudioChunk) string {
	switch chunk.ASRStatus {
	case "pending_offline":
		return "offline_queued"
	case "done":
		return "done"
	default:
		return "queued"
	}
}

var errWriteAudio = errors.New("write local audio")

func writeAudioStorageError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, repo.ErrJobConflict), errors.Is(err, repo.ErrAudioChunkConflict):
		writeError(w, http.StatusConflict, "audio_chunk_conflict", "该录音分片序号已有不同内容。")
	case errors.Is(err, errRecordingPending):
		writeError(w, http.StatusConflict, "recording_pending", "请等待录音分片完成落盘后再导入音频。")
	case errors.Is(err, errWriteAudio):
		writeError(w, http.StatusInternalServerError, "media_write_failed", "本地音频保险箱写入失败。")
	default:
		writeRepoError(w, err)
	}
}

var errRecordingPending = errors.New("staged recording chunks have not been acknowledged")

func (s *Server) translateAndBroadcast(ctx context.Context, lec repo.Lecture, glossary []repo.GlossaryTerm, prevSegs []repo.TranscriptSegment, segments []repo.TranscriptSegment) {
	dsKey, ok := s.resolveChatKey()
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
	f, err := os.CreateTemp(dir, ".media-*.tmp")
	if err != nil {
		return "", "", err
	}
	tmp := f.Name()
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
	if err := fsatomic.Move(tmp, target, true); err != nil {
		_ = os.Remove(tmp)
		return "", "", err
	}
	sum := sha256.Sum256(data)
	return target, hex.EncodeToString(sum[:]), nil
}
