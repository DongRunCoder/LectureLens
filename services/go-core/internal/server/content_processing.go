package server

import (
	"context"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"sync"
)

// RunContentProcessing owns the lifetime of the persisted parsing and
// transcription queues. Automatic indexing shares the same lifetime.
func (s *Server) RunContentProcessing(ctx context.Context) {
	if s.models != nil {
		defer s.models.Close()
	}
	s.refreshLocal(ctx, false)
	var workers sync.WaitGroup
	workers.Add(3)
	go func() { defer workers.Done(); s.RunSnapshotProcessing(ctx) }()
	if s.deps.Repo != nil {
		workers.Add(6)
		go func() { defer workers.Done(); s.runQueue(ctx, repo.SummaryJob, nil, s.processSummary) }()
		go func() { defer workers.Done(); s.runQueue(ctx, repo.RepairJob, nil, s.processRepair) }()
		go func() { defer workers.Done(); s.runQueue(ctx, repo.MediaJob, nil, s.processMedia) }()
		go func() { defer workers.Done(); s.runQueue(ctx, repo.SubtitleJob, nil, s.translateSubtitles) }()
		go func() { defer workers.Done(); s.runQueue(ctx, repo.MockJob, s.mockAvailable, s.processBatch) }()
		go func() { defer workers.Done(); s.runQueue(ctx, repo.IndexJob, s.indexAvailable, s.processBatch) }()
	}
	if s.deps.RAG != nil && s.deps.Vault != nil && s.deps.Repo != nil {
		workers.Add(1)
		go func() { defer workers.Done(); s.deps.RAG.RunIndexer(ctx, s.deps.Vault, s.enqueueAutoIndex) }()
	}
	go func() {
		defer workers.Done()
		s.RunAudioProcessing(ctx)
	}()
	go func() {
		defer workers.Done()
		s.RunDocumentProcessing(ctx)
	}()
	workers.Wait()
}

// WakeWorkerProcessing rechecks pending work when the Worker reconnects.
func (s *Server) WakeWorkerProcessing() {
	s.RetryOfflineAudio()
	s.WakeDocumentProcessing()
}
