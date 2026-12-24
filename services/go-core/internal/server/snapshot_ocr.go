package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/worker"
)

func (s *Server) RunSnapshotProcessing(ctx context.Context) {
	if s.deps.Repo == nil {
		return
	}
	s.runQueue(ctx, repo.SnapshotJob, s.snapshotAvailable, s.recognizeSnapshot)
}

func (s *Server) runQueue(ctx context.Context, kind string, wake <-chan struct{}, run func(context.Context, string)) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		jobs, err := s.deps.Repo.DueJobs(context.WithoutCancel(ctx), kind, 16)
		if err == nil {
			for _, job := range jobs {
				if ctx.Err() != nil {
					return
				}
				run(ctx, job.ID)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-ticker.C:
		}
	}
}

func (s *Server) recognizeSnapshot(ctx context.Context, id string) {
	dbctx := context.WithoutCancel(ctx)
	r := s.deps.Repo
	j, e := r.ClaimJob(dbctx, id, 6*time.Minute)
	if e != nil {
		return
	}
	s.publishJob(j)
	var lecture string
	_ = json.Unmarshal([]byte(j.Parameters), &lecture)
	snap, err := r.GetSnapshot(dbctx, lecture, j.TargetID)
	if err != nil || snap.JobID != j.ID {
		_, _ = r.CommitJobStep(dbctx, j, repo.JobStep{State: "failed", Reason: "snapshot_missing"}, nil)
		return
	}
	step := repo.JobStep{State: "failed", Reason: "worker_unavailable"}
	lec, e := r.GetLecture(dbctx, lecture)
	file, statErr := os.Lstat(snap.ImagePath)
	if e != nil || statErr != nil || !file.Mode().IsRegular() || filepath.Dir(snap.ImagePath) != filepath.Clean(s.snapshotsDir(lecture)) {
		step.Reason = "snapshot_missing"
	} else if s.documentWorker() != nil {
		ocr := s.captureOCRRequest()
		ocr.current = func() error {
			current, e := r.GetJob(dbctx, id)
			if e != nil || current.Generation != j.Generation || current.State != "running" {
				return repo.ErrJobConflict
			}
			return ctx.Err()
		}
		out, e := s.runOCR(ctx, ocr, "/v1/ocr/image", map[string]any{
			"image_path": snap.ImagePath, "vision_base_url": os.Getenv("LECTURE_LENS_VISION_BASE_URL"),
		}, repo.Document{CourseID: lec.CourseID, LectureID: lecture}, "")
		step.Reason = "ocr_unavailable"
		if ctx.Err() != nil {
			step.State = "queued"
			step.Reason = ""
		} else if e != nil {
			var we *worker.WorkerError
			if errors.As(e, &we) {
				switch we.Code {
				case "heic_decoder_unavailable", "invalid_heic", "invalid_image_size", "unsupported_image":
					step.Reason = we.Code
				}
			}
		} else if md := strings.TrimSpace(out.OCRMarkdown); md != "" {
			snap.OCRMarkdown = md
			snap.ParseSource = out.ParseSource
			step = repo.JobStep{State: "done", Progress: 1, ResultRef: snap.ID}
		}
	}
	saved, e := r.FinishSnapshot(dbctx, j, snap, step)
	if e == nil {
		s.publishJob(saved)
	}
}
