package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func (s *Server) handleListTranscripts(w http.ResponseWriter, r *http.Request) {
	lecID := r.PathValue("id")
	if _, err := s.deps.Repo.GetLecture(r.Context(), lecID); err != nil {
		writeRepoError(w, err)
		return
	}
	segments, err := s.deps.Repo.ListTranscriptSegments(r.Context(), lecID)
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
	for _, c := range chunks {
		if c.ASRStatus == "pending_offline" {
			pendingOffline++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"segments":        segments,
		"chunks":          chunks,
		"pending_offline": pendingOffline,
	})
}

func (s *Server) handleReprocessOffline(w http.ResponseWriter, r *http.Request) {
	lec, err := s.deps.Repo.GetLecture(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	chunks, err := s.deps.Repo.ListAudioChunks(r.Context(), lec.ID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	processed := 0
	remaining := 0
	lastMode := ""
	lastNotice := ""
	for _, c := range chunks {
		if c.ASRStatus != "pending_offline" {
			continue
		}
		header, err := os.ReadFile(c.FilePath)
		if err != nil {
			remaining++
			continue
		}
		_, mime, ok := asr.DetectAudioContentType(header)
		if !ok {
			mime = "audio/wav"
		}
		res, _ := s.processAudioChunk(r.Context(), lec, c, mime, true)
		lastMode = res.Mode
		lastNotice = res.FallbackNotice
		if res.Mode == "offline_queued" {
			remaining++
		} else {
			processed++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"processed":       processed,
		"remaining":       remaining,
		"asr_mode":        lastMode,
		"fallback_notice": lastNotice,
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
	inserted, err := s.deps.Repo.InsertTranscriptSegments(r.Context(), lec.ID, toInsert)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if body.Translate && len(inserted) > 0 {
		glossary, _ := s.deps.Repo.ListCourseGlossary(r.Context(), lec.CourseID)
		// Translate in compact batches of 15 segments so prompts stay fast & bounded.
		for start := 0; start < len(inserted); start += 15 {
			end := min(len(inserted), start+15)
			var prev []repo.TranscriptSegment
			if start > 0 {
				prev = inserted[max(0, start-3):start]
			}
			s.translateAndBroadcast(r.Context(), lec, glossary, prev, inserted[start:end])
		}
	}
	_ = s.deps.Repo.UpdateLectureState(r.Context(), lec.ID, "recorded", lec.DurationMS)
	writeJSON(w, http.StatusCreated, map[string]any{
		"imported_count": len(inserted),
		"segments":       inserted,
	})
}

func (s *Server) handleImportAudio(w http.ResponseWriter, r *http.Request) {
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
	file, _, err := r.FormFile("audio")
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
	ext, mime, ok := asr.DetectAudioContentType(rawBytes)
	if !ok {
		writeError(w, http.StatusBadRequest, "unsupported_audio_format", "仅支持 WAV / WebM / MP3 / M4A / OGG / FLAC 录音文件。")
		return
	}

	existing, _ := s.deps.Repo.ListAudioChunks(r.Context(), lec.ID)
	nextSeq := len(existing)
	filePath, sumHex, err := writeAtomicAudioFile(s.mediaDir(lec.ID), fmt.Sprintf("import-%05d%s", nextSeq, ext), rawBytes)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "media_write_failed", "保存导入音频失败。")
		return
	}
	chunk, err := s.deps.Repo.UpsertAudioChunk(r.Context(), repo.AudioChunk{
		LectureID: lec.ID, SeqIndex: nextSeq, StartMS: 0, EndMS: 5000,
		FilePath: filePath, ASRStatus: "saved", SHA256: sumHex,
	})
	if err != nil {
		writeRepoError(w, err)
		return
	}
	res, segments := s.processAudioChunk(r.Context(), lec, chunk, mime, r.FormValue("translate") != "false")
	_ = s.deps.Repo.UpdateLectureState(r.Context(), lec.ID, "recorded", lec.DurationMS)
	writeJSON(w, http.StatusCreated, map[string]any{
		"chunk":           chunk,
		"asr_mode":        res.Mode,
		"fallback_notice": res.FallbackNotice,
		"segments":        segments,
	})
}

func (s *Server) handleStreamAudioChunk(w http.ResponseWriter, r *http.Request) {
	lecID := r.PathValue("id")
	chunkID := r.PathValue("chunkId")
	chunk, err := s.deps.Repo.GetAudioChunk(r.Context(), lecID, chunkID)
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
		TermEn      string `json:"term_en"`
		TermZh      string `json:"term_zh"`
		Explanation string `json:"explanation"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "术语请求体格式无效。")
		return
	}
	term, err := s.deps.Repo.UpsertGlossaryTerm(r.Context(), r.PathValue("courseId"), body.TermEn, body.TermZh, body.Explanation)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, term)
}
