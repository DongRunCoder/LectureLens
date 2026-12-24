package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/exam"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

type mockOptions struct {
	Title         string                 `json:"title"`
	Mode          string                 `json:"mode"`
	QuestionCount int                    `json:"question_count"`
	Format        exam.MockFormatOptions `json:"format"`
	RequestID     string                 `json:"request_id,omitempty"`
}
type indexOptions struct {
	Chain     string `json:"auto_chain,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

func (s *Server) enqueueAutoIndex(ctx context.Context, id, chain string) error {
	data, _ := json.Marshal(indexOptions{Chain: chain})
	j, e := s.deps.Repo.ScheduleBatch(ctx, repo.JobSpec{Type: repo.IndexJob, Target: id, Parameters: string(data), Total: 100}, false)
	if e == nil && j.State == "queued" {
		notifyAudioWorker(s.indexAvailable)
	}
	return e
}
func (s *Server) startBatch(w http.ResponseWriter, r *http.Request, kind string, opts any) (any, error, bool) {
	async := strings.EqualFold(strings.TrimSpace(r.Header.Get("Prefer")), "respond-async")
	data, err := json.Marshal(opts)
	if err != nil {
		return nil, err, false
	}
	job, err := s.deps.Repo.ScheduleBatch(r.Context(), repo.JobSpec{Type: kind, Target: r.PathValue("courseId"), Parameters: string(data), Total: 100}, !async)
	if err != nil {
		return nil, err, false
	}
	if async {
		s.publishJob(job)
		s.wakeBatch(job)
		writeJSON(w, 202, map[string]any{"job": job, "job_id": job.ID})
		return nil, nil, true
	}
	result, err := s.executeBatch(r.Context(), job)
	return result, err, false
}
func (s *Server) wakeBatch(j repo.Job) {
	if j.State != "queued" {
		return
	}
	switch j.JobType {
	case repo.MockJob:
		notifyAudioWorker(s.mockAvailable)
	case repo.IndexJob:
		notifyAudioWorker(s.indexAvailable)
	case repo.SnapshotJob:
		notifyAudioWorker(s.snapshotAvailable)
	}
}
func (s *Server) processBatch(ctx context.Context, id string) {
	j, err := s.deps.Repo.ClaimJob(context.WithoutCancel(ctx), id, time.Hour)
	if err == nil {
		_, _ = s.executeBatch(ctx, j)
	}
}

type batchKey struct {
	ID         string
	Generation int64
}

func (s *Server) executeBatch(parent context.Context, j repo.Job) (any, error) {
	ctx, cancel := context.WithCancel(parent)
	k := batchKey{j.ID, j.Generation}
	s.batchCancels.Store(k, cancel)
	defer cancel()
	defer s.batchCancels.Delete(k)
	r := s.deps.Repo
	s.publishJob(j)
	ctx = repo.WithBatch(ctx, j, s.publishJob)
	var result any
	err := r.ReportBatchProgress(ctx, 1)
	if err == nil {
		switch j.JobType {
		case repo.MockJob:
			var opts mockOptions
			if err = json.Unmarshal([]byte(j.Parameters), &opts); err == nil {
				key, _ := s.resolveChatKey()
				result, err = s.examEngine().GenerateAdaptiveMockExamWithOptions(ctx, j.TargetID, opts.Title, opts.Mode, opts.QuestionCount, opts.Format, key)
			}
		case repo.IndexJob:
			var opts indexOptions
			if err = json.Unmarshal([]byte(j.Parameters), &opts); err == nil {
				targets, guard := s.deps.Vault.CaptureEmbeddingCredentials()
				if opts.Chain != "" {
					result, err = s.deps.RAG.IndexScheduled(ctx, j.TargetID, opts.Chain, guard)
				} else {
					var target secrets.RouteTarget
					if len(targets) > 0 {
						target = targets[0]
					}
					result, err = s.deps.RAG.RebuildCourseIndexGuarded(ctx, j.TargetID, target.APIKey, target.BaseURL, target.Model, guard)
				}
			}
		default:
			err = repo.ErrInvalidInput
		}
	}
	dbctx := context.WithoutCancel(ctx)
	latest, e := r.GetJob(dbctx, j.ID)
	if e != nil {
		return nil, e
	}
	if latest.State == "done" {
		s.publishJob(latest)
		return result, err
	}
	if latest.State != "running" || latest.Generation != j.Generation {
		return nil, repo.ErrJobConflict
	}
	step := repo.JobStep{State: "failed", Progress: latest.ProgressCurrent, Reason: "batch_failed"}
	switch {
	case repo.SpendPause(err) != "":
		step.State = "paused"
		step.Reason = repo.SpendPause(err)
	case errors.Is(err, exam.ErrNoReviewTopics):
		step.Reason = "no_review_topics"
	case parent.Err() != nil:
		step.State = "queued"
		step.Reason = ""
		step.RetryAtMS = time.Now().Add(time.Second).UnixMilli()
	case err == nil:
		// Empty indexes have no generation transaction. A degraded index leaves
		// the previous generation queryable and returns its report to legacy clients.
		if report, ok := result.(rag.IndexReport); ok && report.DegradedReason != "" {
			step.Reason = "index_unavailable"
		} else {
			step.State = "done"
			step.Progress = j.ProgressTotal
			step.Reason = ""
			step.ResultRef = j.TargetID
		}
	}
	latest, e = r.CommitJobStep(dbctx, j, step, nil)
	if e != nil {
		return nil, e
	}
	s.publishJob(latest)
	return result, err
}
