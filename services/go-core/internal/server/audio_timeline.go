package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

// correctLegacyAudioTimeline runs under storageFilesMu before an append. Old imports
// stored [0,5000] for every source. Rebuild identifiable, readable intervals without
// moving already-anchored recordings or independently timed artifacts.
func (s *Server) correctLegacyAudioTimeline(ctx context.Context, lec repo.Lecture) error {
	if lec.Status == "recording" {
		return nil
	}
	chunks, err := s.deps.Repo.ListAudioChunks(ctx, lec.ID)
	if err != nil {
		return err
	}
	legacy := func(c repo.AudioChunk) bool {
		return c.StartMS == 0 && c.EndMS == 5000 && strings.HasPrefix(filepath.Base(c.FilePath), "import-")
	}
	var corrections []repo.AudioChunk
	var cursor int64
	// Bound legacy probing so resuming a lecture does not wait for a degraded Worker.
	probeCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	for i, c := range chunks {
		if !legacy(c) {
			cursor = max(cursor, c.EndMS)
			continue
		}
		if probeCtx.Err() != nil || !s.claimAudioWork(c.ID) {
			break
		}
		defer s.releaseAudioWork(c.ID)
		duration, err := s.existingAudioDuration(probeCtx, c)
		if err != nil {
			break
		}
		for _, later := range chunks[i+1:] {
			if !legacy(later) && later.StartMS < cursor+duration {
				// Preserve the existing anchor if the legacy import cannot be placed safely.
				return s.deps.Repo.CorrectLegacyAudioBounds(ctx, lec.ID, corrections)
			}
		}
		if cursor != c.StartMS || cursor+duration != c.EndMS {
			c.StartMS, c.EndMS = cursor, cursor+duration
			corrections = append(corrections, c)
		}
		cursor += duration
	}
	return s.deps.Repo.CorrectLegacyAudioBounds(ctx, lec.ID, corrections)
}

func (s *Server) existingAudioDuration(ctx context.Context, c repo.AudioChunk) (int64, error) {
	rootPath, err := filepath.Abs(s.mediaDir(c.LectureID))
	if err != nil {
		return 0, err
	}
	path, err := filepath.Abs(c.FilePath)
	if err != nil || filepath.Dir(path) != rootPath {
		return 0, os.ErrNotExist
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0, os.ErrNotExist
	}
	if strings.EqualFold(filepath.Ext(path), ".wav") {
		file, err := os.Open(path)
		if err != nil {
			return 0, err
		}
		defer file.Close()
		ms, err := asr.WAVFileDurationMS(file, info.Size())
		if !errors.Is(err, asr.ErrCompressedWAV) {
			return ms, err
		}
	}
	return s.probeAudioDuration(ctx, path)
}
