package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/dongruncoder/lecture-lens/go-core/internal/worker"
)

func (s *Server) handleListTranscripts(w http.ResponseWriter, r *http.Request) {
	lecID := r.PathValue("id")
	if _, err := s.deps.Repo.GetLecture(r.Context(), lecID); err != nil {
		writeRepoError(w, err)
		return
	}
	segments, err := s.deps.Repo.ListEvidenceSegments(r.Context(), lecID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	chunks, err := s.deps.Repo.ListAudioChunks(r.Context(), lecID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	pendingOffline := 0
	nextSeq := 0
	for _, c := range chunks {
		nextSeq = max(nextSeq, c.SeqIndex+1)
		if c.ASRStatus == "pending_offline" {
			pendingOffline++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"segments":        segments,
		"chunks":          chunks,
		"pending_offline": pendingOffline,
		"next_seq_index":  nextSeq,
	})
}

func (s *Server) handleReprocessOffline(w http.ResponseWriter, r *http.Request) {
	lec, err := s.deps.Repo.GetLecture(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	remaining, err := s.deps.Repo.RequeueLectureAudio(r.Context(), lec.ID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	mode, notice := "", "没有待补转写的录音分片。"
	if remaining > 0 {
		notifyAudioWorker(s.audioAvailable)
		mode, notice = "queued", fmt.Sprintf("已将 %d 个录音分片加入后台转写队列。", remaining)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"processed":       0,
		"remaining":       remaining,
		"asr_mode":        mode,
		"fallback_notice": notice,
	})
}

func (s *Server) handleImportTranscript(w http.ResponseWriter, r *http.Request) {
	lec, err := s.deps.Repo.GetLecture(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4*1024*1024)
	var body struct {
		Content   string `json:"content"`
		Mode      string `json:"mode"`
		Replace   string `json:"replace_import_id"`
		RequestID string `json:"request_id"`
		Translate bool   `json:"translate"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "字幕导入请求体格式无效。")
		return
	}
	utterances, err := asr.ParseSubtitleFile(body.Content)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_subtitle", "未识别到有效的 WebVTT (.vtt) 或 SubRip (.srt) 时间轴字幕。")
		return
	}
	toInsert := make([]repo.TranscriptSegment, 0, len(utterances))
	for _, u := range utterances {
		toInsert = append(toInsert, repo.TranscriptSegment{
			StartMS: u.StartMS, EndMS: u.EndMS, RawText: u.Text,
		})
	}
	s.audioSessionMu.Lock()
	out, err := s.deps.Repo.ImportSubtitles(r.Context(), lec.ID, body.RequestID, body.Mode, body.Replace, body.Translate, toInsert)
	s.audioSessionMu.Unlock()
	if errors.Is(err, repo.ErrRecordingActive) {
		writeError(w, 409, "recording_active", "请先保存并结束录音再导入字幕。")
		return
	}
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if j, e := s.deps.Repo.GetJob(r.Context(), out.JobID); e == nil {
		s.publishJob(j)
	}
	code := http.StatusCreated
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Prefer")), "respond-async") {
		code = http.StatusAccepted
	}
	writeJSON(w, code, out)
}

func (s *Server) handleImportAudio(w http.ResponseWriter, r *http.Request) {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Prefer")), "respond-async") {
		s.handleImportMedia(w, r)
		return
	}
	lec, err := s.deps.Repo.GetLecture(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 100*1024*1024)
	if err := r.ParseMultipartForm(32 * 1024 * 1024); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_multipart", "音频导入表单无效或超出 100MB 限制。")
		return
	}
	file, info, err := r.FormFile("audio")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing_audio", "请选择音频文件。")
		return
	}
	defer file.Close()

	rawBytes, err := io.ReadAll(io.LimitReader(file, 100*1024*1024))
	if err != nil || len(rawBytes) < 12 {
		writeError(w, http.StatusBadRequest, "invalid_audio", "音频文件损坏或为空。")
		return
	}
	ext, _, ok := asr.DetectAudioContentType(rawBytes)
	if !ok {
		writeError(w, http.StatusBadRequest, "unsupported_audio_format", "仅支持 WAV / WebM / MP3 / M4A / OGG / FLAC 录音文件。")
		return
	}
	durationMS, err := s.importedAudioDuration(r.Context(), ext, rawBytes)
	if err != nil {
		var workerErr *worker.WorkerError
		if errors.As(err, &workerErr) && (workerErr.Code == "worker_unavailable" || workerErr.Code == "worker_unreachable") {
			writeError(w, http.StatusServiceUnavailable, "audio_probe_unavailable", "本地音频解析服务暂不可用，请稍后重试或导入 WAV 文件。")
		} else {
			writeError(w, http.StatusBadRequest, "invalid_audio_duration", "无法读取音频时长。请确认文件可正常播放后重试。")
		}
		return
	}

	if durationMS > 30000 && s.documentWorker() != nil {
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			writeRepoError(w, err)
			return
		}
		src, err := stageMedia(s.mediaDir(lec.ID), file, info.Filename)
		if err != nil {
			writeAudioStorageError(w, err)
			return
		}
		request := r.FormValue("request_id")
		if request == "" {
			request = src.hash
		}
		j, err := s.scheduleMedia(r.Context(), lec, src, request, repo.MediaOptions{Translate: r.FormValue("translate") != "false", Local: r.FormValue("audio_local_only") == "true"})
		if err != nil || j.InputRevision != src.id {
			_ = os.Remove(src.path)
		}
		if err != nil {
			writeRepoError(w, err)
			return
		}
		s.processMedia(r.Context(), j.ID)
		j, err = s.deps.Repo.GetJob(r.Context(), j.ID)
		if err != nil {
			writeRepoError(w, err)
			return
		}
		if j.State != "done" {
			status := 503
			if j.ErrorCode == "invalid_media" {
				status = 400
			}
			writeJSON(w, status, map[string]any{"job_id": j.ID, "error": map[string]string{"code": j.ErrorCode, "message": "原件已保留，请检查分片任务。"}})
			return
		}
		original, err := s.deps.Repo.MediaOriginal(r.Context(), lec.ID, j.InputRevision)
		if err != nil {
			writeRepoError(w, err)
			return
		}
		writeJSON(w, 201, map[string]any{"chunk": original, "asr_mode": "queued", "segments": []repo.TranscriptSegment{}, "job_id": j.ID})
		return
	}
	chunk, err := s.persistAudioChunk(r.Context(), repo.AudioChunk{
		AudioLocalOnly: r.FormValue("audio_local_only") == "true",
		LectureID:      lec.ID, SeqIndex: -1, EndMS: durationMS,
		TranslationPending: r.FormValue("translate") != "false",
	}, ext, rawBytes)
	if err != nil {
		writeAudioStorageError(w, err)
		return
	}
	// The durable queue owns ASR and translation after the upload, including
	// when the requester navigates away or the worker needs to restart.
	notifyAudioWorker(s.audioAvailable)
	mode, notice := "queued", "音频已保存，将在后台转写。"
	if cloudKey, _ := s.deps.Vault.Get(secrets.ProviderCloudASR); !s.deps.ASR.HasRoute(cloudKey) || cloudKey == "" && s.deps.Worker != nil && !s.localASRStatus().Ready {
		mode, notice = "offline_queued", "音频已保存，配置转写服务后可继续处理。"
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"chunk":           chunk,
		"asr_mode":        mode,
		"fallback_notice": notice,
		"segments":        []repo.TranscriptSegment{},
	})
}

func (s *Server) importedAudioDuration(ctx context.Context, ext string, data []byte) (int64, error) {
	if ext == ".wav" {
		ms, err := asr.WAVDurationMS(data)
		if !errors.Is(err, asr.ErrCompressedWAV) {
			return ms, err
		}
	}
	if s.deps.Worker == nil {
		return 0, &worker.WorkerError{Code: "worker_unavailable"}
	}
	file, err := os.CreateTemp("", "lecture-lens-audio-*"+ext)
	if err != nil {
		return 0, err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err := errors.Join(err, file.Close()); err != nil {
		return 0, err
	}
	return s.probeAudioDuration(ctx, file.Name())
}

func (s *Server) probeAudioDuration(ctx context.Context, filePath string) (int64, error) {
	if s.deps.Worker == nil {
		return 0, &worker.WorkerError{Code: "worker_unavailable"}
	}
	var response struct {
		DurationMS int64 `json:"duration_ms"`
	}
	if err := s.deps.Worker.PostJSON(ctx, "/v1/asr/duration", map[string]string{"audio_path": filePath}, &response); err != nil {
		return 0, err
	}
	if response.DurationMS <= 0 || response.DurationMS >= 1<<52 {
		return 0, errors.New("invalid audio duration")
	}
	return response.DurationMS, nil
}

func (s *Server) handleStreamAudioChunk(w http.ResponseWriter, r *http.Request) {
	lecID := r.PathValue("id")
	chunkID := r.PathValue("chunkId")
	chunk, err := s.deps.Repo.GetAudioChunk(r.Context(), lecID, chunkID)
	if errors.Is(err, repo.ErrNotFound) {
		chunk, err = s.deps.Repo.MediaOriginal(r.Context(), lecID, chunkID)
	}
	if err != nil {
		writeRepoError(w, err)
		return
	}
	expectedDir, _ := filepath.Abs(s.mediaDir(lecID))
	actualPath, _ := filepath.Abs(chunk.FilePath)
	if !strings.HasPrefix(actualPath, expectedDir+string(os.PathSeparator)) {
		writeError(w, http.StatusForbidden, "forbidden_path", "音频文件路径受限。")
		return
	}
	f, err := os.Open(actualPath)
	if err != nil {
		writeError(w, http.StatusNotFound, "audio_missing", "本地音频分片不存在或已被自动清理。")
		return
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "audio_stat_failed", "无法读取音频文件信息。")
		return
	}
	if mime := audioFileMIME(actualPath); mime != "" {
		w.Header().Set("Content-Type", mime)
	}
	w.Header().Set("X-Audio-Start-Ms", strconv.FormatInt(chunk.StartMS, 10))
	w.Header().Set("Access-Control-Expose-Headers", "X-Audio-Start-Ms")
	http.ServeContent(w, r, filepath.Base(actualPath), stat.ModTime(), f)
}

func (s *Server) handleListGlossary(w http.ResponseWriter, r *http.Request) {
	terms, err := s.deps.Repo.ListCourseGlossary(r.Context(), r.PathValue("courseId"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"terms": terms})
}

func (s *Server) handleUpsertGlossary(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var body struct {
		TermEn       string  `json:"term_en"`
		TermZh       string  `json:"term_zh"`
		Explanation  string  `json:"explanation"`
		PhoneticHint *string `json:"phonetic_hint"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "术语请求体格式无效。")
		return
	}
	term, err := s.deps.Repo.UpsertGlossaryTermWithHint(r.Context(), r.PathValue("courseId"), body.TermEn, body.TermZh, body.Explanation, body.PhoneticHint)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, term)
}
