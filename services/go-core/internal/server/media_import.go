package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/backup"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/worker"
	"github.com/google/uuid"
)

const mediaUploadLimit int64 = 2 << 30
const mediaReserve = 512 << 20

var errMediaSpace = errors.New("media storage reserve")

type mediaSource struct{ id, path, hash string }

func stageMedia(dir string, src io.Reader, filename string) (result mediaSource, err error) {
	var header [12]byte
	if _, err = io.ReadFull(src, header[:]); err != nil {
		return
	}
	ext, _, ok := asr.DetectAudioContentType(header[:])
	if !ok {
		return result, repo.ErrInvalidInput
	}
	hint := strings.ToLower(filepath.Ext(filename))
	if ext == ".webm" && hint == ".mkv" || ext == ".m4a" && (hint == ".mp4" || hint == ".mov") {
		ext = hint
	}
	result.id = uuid.NewString()
	result.path = filepath.Join(dir, "source-"+result.id+ext)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return
	}
	file, err := os.OpenFile(result.path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return result, err
	}
	defer func() {
		if e := file.Close(); err == nil {
			err = e
		}
		if err != nil {
			_ = os.Remove(result.path)
		}
	}()
	sum := sha256.New()
	dest := io.MultiWriter(file, sum)
	if _, err = dest.Write(header[:]); err != nil {
		return
	}
	total := int64(len(header))
	for {
		const step = 8 << 20
		free, e := backup.AvailableBytes(dir)
		if e != nil || free < mediaReserve+step {
			return result, errMediaSpace
		}
		n, e := io.CopyN(dest, src, step)
		total += n
		if total > mediaUploadLimit {
			return result, repo.ErrInvalidInput
		}
		if errors.Is(e, io.EOF) {
			break
		}
		if e != nil {
			return result, e
		}
	}
	result.hash = fmt.Sprintf("%x", sum.Sum(nil))
	return result, file.Sync()
}
func (s *Server) handleImportMedia(w http.ResponseWriter, r *http.Request) {
	lec, err := s.deps.Repo.GetLecture(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if !s.mediaUploadMu.TryLock() {
		writeError(w, 409, "upload_busy", "请等待当前媒体上传完成。")
		return
	}
	defer s.mediaUploadMu.Unlock()
	limit := mediaUploadLimit + (1 << 20)
	if strings.HasSuffix(r.URL.Path, "/import-audio") {
		limit = 100 << 20
	}
	if r.ContentLength > limit {
		writeError(w, 413, "media_too_large", "文件超出当前接口的大小限制。")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	reader, err := r.MultipartReader()
	if err != nil {
		writeError(w, 400, "invalid_multipart", "媒体表单无效。")
		return
	}
	var source mediaSource
	defer func() {
		if source.path != "" {
			_ = os.Remove(source.path)
		}
	}()
	fields := map[string]string{}
	for i := 0; ; i++ {
		part, e := reader.NextPart()
		if e == io.EOF {
			break
		}
		if e != nil || i >= 8 {
			writeError(w, 400, "invalid_multipart", "媒体表单无效。")
			return
		}
		name := part.FormName()
		if name == "audio" || name == "media" {
			if source.path != "" {
				writeError(w, 400, "duplicate_media", "每次只能导入一个媒体文件。")
				return
			}
			staged, e := stageMedia(s.mediaDir(lec.ID), part, part.FileName())
			if errors.Is(e, errMediaSpace) {
				writeError(w, 507, "insufficient_storage", "请保留至少 512 MiB 磁盘空间。")
				return
			}
			if e != nil {
				writeError(w, 400, "invalid_media", "无法保存媒体，检查格式和 2 GiB 大小限制。")
				return
			}
			source = staged
		} else {
			val, e := io.ReadAll(io.LimitReader(part, 129))
			if e != nil || len(val) > 128 {
				writeRepoError(w, repo.ErrInvalidInput)
				return
			}
			fields[name] = string(val)
		}
	}
	local := fields["audio_local_only"]
	if source.path == "" || local != "" && local != "true" && local != "false" {
		writeRepoError(w, repo.ErrInvalidInput)
		return
	}
	request := fields["request_id"]
	if request == "" {
		request = source.hash
	}
	j, err := s.scheduleMedia(r.Context(), lec, source, request, repo.MediaOptions{Translate: fields["translate"] != "false", Local: local == "true"})
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if j.InputRevision == source.id {
		source.path = ""
	}
	s.publishJob(j)
	writeJSON(w, 202, map[string]any{"job_id": j.ID, "job": j, "import_id": j.InputRevision})
}
func (s *Server) scheduleMedia(ctx context.Context, l repo.Lecture, src mediaSource, request string, opts repo.MediaOptions) (repo.Job, error) {
	s.storageFilesMu.Lock()
	defer s.storageFilesMu.Unlock()
	pending, err := s.hasPendingRecording(map[string]bool{l.ID: true})
	if err != nil {
		return repo.Job{}, err
	}
	if pending {
		return repo.Job{}, repo.ErrRecordingActive
	}
	if err = s.correctLegacyAudioTimeline(ctx, l); err != nil {
		return repo.Job{}, err
	}
	return s.deps.Repo.ScheduleMedia(ctx, src.id, l.ID, request, src.path, src.hash, opts)
}

func (s *Server) processMedia(parent context.Context, id string) {
	s.mediaSplitMu.Lock()
	defer s.mediaSplitMu.Unlock()
	r := s.deps.Repo
	db := context.WithoutCancel(parent)
	j, err := r.ClaimJob(db, id, 15*time.Minute)
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	k := batchKey{j.ID, j.Generation}
	s.batchCancels.Store(k, cancel)
	defer s.batchCancels.Delete(k)
	defer cancel()
	s.publishJob(j)
	finish := func(state, reason string) {
		step := repo.JobStep{State: state, Reason: reason}
		if state == "queued" {
			step.RetryAtMS = time.Now().Add(30 * time.Second).UnixMilli()
		}
		if end, err := r.CommitJobStep(db, j, step, nil); err == nil {
			s.publishJob(end)
		}
	}
	orig, err := r.MediaOriginal(ctx, j.TargetID, j.InputRevision)
	if err != nil || filepath.Dir(orig.FilePath) != s.mediaDir(j.TargetID) || strings.TrimSuffix(filepath.Base(orig.FilePath), filepath.Ext(orig.FilePath)) != "source-"+j.InputRevision {
		finish("failed", "missing_media")
		return
	}
	caller := s.documentWorker()
	if caller == nil {
		finish("queued", "worker_unavailable")
		return
	}
	var out repo.MediaManifest
	err = caller.PostJSONWithHeaders(ctx, "/v1/asr/split", map[string]any{"audio_path": orig.FilePath, "generation": j.Generation}, nil, &out)
	if err != nil {
		var failure *worker.WorkerError
		if errors.As(err, &failure) && failure.Status == 400 {
			finish("failed", "invalid_media")
		} else if errors.As(err, &failure) && failure.Status == 507 {
			finish("paused", "insufficient_storage")
		} else {
			finish("queued", "worker_unavailable")
		}
		return
	}
	prefix := strings.TrimSuffix(orig.FilePath, filepath.Ext(orig.FilePath))
	committed := false
	defer func() {
		if !committed {
			for _, part := range out.Slices {
				if part.Path != "" {
					_ = os.Remove(part.Path)
				}
			}
		}
	}()
	if len(out.Slices) > 900 || len(out.Slices) == 0 {
		finish("failed", "invalid_manifest")
		return
	}
	for i := range out.Slices {
		part := &out.Slices[i]
		part.Path = fmt.Sprintf("%s-%d-%d.wav", prefix, j.Generation, i)
		if part.End <= part.Start || part.End-part.Start > 480000 {
			finish("failed", "invalid_manifest")
			return
		}
		info, e := os.Lstat(part.Path)
		if e != nil || !info.Mode().IsRegular() || info.Size() != 44+(part.End-part.Start)*2 {
			finish("failed", "invalid_slice")
			return
		}
		raw, e := os.ReadFile(part.Path)
		if e != nil {
			finish("failed", "invalid_slice")
			return
		}
		if _, e = asr.WAVDurationMS(raw); e != nil {
			finish("failed", "invalid_slice")
			return
		}
		part.Hash = fmt.Sprintf("%x", sha256.Sum256(raw))
	}
	s.storageFilesMu.Lock()
	end, err := r.CommitMedia(db, j, out)
	s.storageFilesMu.Unlock()
	if errors.Is(err, repo.ErrRecordingActive) {
		finish("queued", "recording_active")
		return
	}
	if err != nil {
		finish("failed", "media_commit_failed")
		return
	}
	committed = true
	s.publishJob(end)
	notifyAudioWorker(s.audioAvailable)
}
