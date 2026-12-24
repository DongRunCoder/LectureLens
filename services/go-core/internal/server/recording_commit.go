package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

const maxRecordingChunkBytes = 16 * 1024 * 1024

var recordingStagePattern = regexp.MustCompile(`^([\w-]{1,128})~([0-9]+)\.([0-9]+)\.([0-9]+)\.(true|false)\.([a-f0-9]{64})(?:\.([\w-]{0,64})\.(true|false))?(\.[a-z0-9]+)$`)

func (s *Server) recordingCommitDir() string {
	return filepath.Join(s.storageDir(), "recording-pending", "core")
}

func (s *Server) persistAudioChunk(ctx context.Context, chunk repo.AudioChunk, ext string, data []byte) (repo.AudioChunk, error) {
	s.storageFilesMu.Lock()
	defer s.storageFilesMu.Unlock()
	lec, err := s.deps.Repo.GetLecture(ctx, chunk.LectureID)
	if err != nil {
		return repo.AudioChunk{}, err
	}
	if chunk.SeqIndex < 0 {
		return s.persistImportedAudio(ctx, lec, chunk, ext, data)
	}
	// Complete the local handoff even if the HTTP client disconnected after
	// providing all the bytes. The staged original survives a Core shutdown.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return s.commitRecordedAudio(saveCtx, chunk, ext, data)
}

func (s *Server) persistImportedAudio(ctx context.Context, lec repo.Lecture, chunk repo.AudioChunk, ext string, data []byte) (repo.AudioChunk, error) {
	if lec.Status == "recording" {
		return repo.AudioChunk{}, repo.ErrRecordingActive
	}
	pending, err := s.hasPendingRecording(map[string]bool{lec.ID: true})
	if err != nil {
		return repo.AudioChunk{}, err
	}
	if pending {
		return repo.AudioChunk{}, errRecordingPending
	}
	if err := s.correctLegacyAudioTimeline(ctx, lec); err != nil {
		return repo.AudioChunk{}, err
	}
	chunk.SeqIndex, err = s.deps.Repo.NextAudioChunkIndex(ctx, lec.ID)
	if err != nil {
		return repo.AudioChunk{}, err
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	chunk, err = s.writeOriginalAudio(chunk, ext, data)
	if err != nil {
		return repo.AudioChunk{}, err
	}
	saved, err := s.deps.Repo.StoreImportedAudio(saveCtx, chunk)
	if err != nil {
		s.discardUnreferencedUpload(saveCtx, chunk.FilePath)
	}
	return saved, err
}

func (s *Server) writeOriginalAudio(chunk repo.AudioChunk, ext string, data []byte) (repo.AudioChunk, error) {
	if chunk.SHA256 == "" {
		chunk.SHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	name := fmt.Sprintf("chunk-%05d-%s%s", chunk.SeqIndex, chunk.SHA256, ext)
	path, _, err := writeAtomicAudioFile(s.mediaDir(chunk.LectureID), name, data)
	if err != nil {
		return repo.AudioChunk{}, fmt.Errorf("%w: %w", errWriteAudio, err)
	}
	chunk.FilePath, chunk.ASRStatus = path, "saved"
	return chunk, nil
}

// The staging file encodes the full identity. Publishing it atomically leaves
// one recoverable input across failures between the audio file and SQLite.
func (s *Server) commitRecordedAudio(ctx context.Context, chunk repo.AudioChunk, ext string, data []byte) (repo.AudioChunk, error) {
	chunk.SHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
	if err := s.deps.Repo.BindChunk(ctx, &chunk); err != nil {
		return repo.AudioChunk{}, err
	}
	metadata := ""
	if chunk.CaptureID != "" || chunk.AudioLocalOnly {
		metadata = fmt.Sprintf(".%s.%t", chunk.CaptureID, chunk.AudioLocalOnly)
	}
	queueDir := s.recordingCommitDir()
	name := fmt.Sprintf("%s~%d.%d.%d.%t.%s%s", chunk.LectureID, chunk.SeqIndex,
		chunk.StartMS, chunk.EndMS, chunk.TranslationPending, chunk.SHA256, metadata+ext)
	queued := filepath.Join(queueDir, name)
	existing, err := s.deps.Repo.GetAudioChunkAtSequence(ctx, chunk.LectureID, chunk.SeqIndex)
	switch {
	case err == nil:
		if existing.SHA256 != chunk.SHA256 || existing.StartMS != chunk.StartMS || existing.EndMS != chunk.EndMS {
			return repo.AudioChunk{}, repo.ErrAudioChunkConflict
		}
		if err := s.verifyCommittedAudio(ctx, &existing, data); err != nil {
			return repo.AudioChunk{}, err
		}
		chunk = existing
	case errors.Is(err, repo.ErrNotFound):
		if err := stageOriginalAudio(queueDir, name, data); err != nil {
			return repo.AudioChunk{}, err
		}
		chunk, err = s.writeOriginalAudio(chunk, ext, data)
		if err != nil {
			return repo.AudioChunk{}, err
		}
		chunk, err = s.deps.Repo.UpsertAudioChunk(ctx, chunk)
		if err != nil {
			return repo.AudioChunk{}, err
		}
	default:
		return repo.AudioChunk{}, err
	}
	if err := os.Remove(queued); err != nil && !errors.Is(err, os.ErrNotExist) {
		return repo.AudioChunk{}, fmt.Errorf("%w: %w", errWriteAudio, err)
	}
	return chunk, nil
}

func stageOriginalAudio(dir, name string, data []byte) error {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %w", errWriteAudio, err)
	}
	sequence, _, _ := strings.Cut(name, ".")
	for _, entry := range entries {
		if entry.Name() != name && strings.HasPrefix(entry.Name(), sequence+".") {
			return repo.ErrAudioChunkConflict
		}
	}
	if same, err := audioFileMatches(filepath.Join(dir, name), data); err == nil && same {
		return nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %w", errWriteAudio, err)
	}
	if _, _, err := writeAtomicAudioFile(dir, name, data); err != nil {
		return fmt.Errorf("%w: %w", errWriteAudio, err)
	}
	return nil
}

func audioFileMatches(path string, data []byte) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("audio path is not an ordinary file: %s", filepath.Base(path))
	}
	if info.Size() != int64(len(data)) {
		return false, nil
	}
	saved, err := os.ReadFile(path)
	return err == nil && bytes.Equal(saved, data), err
}

func (s *Server) verifyCommittedAudio(ctx context.Context, chunk *repo.AudioChunk, data []byte) error {
	rel, err := filepath.Rel(s.mediaDir(chunk.LectureID), chunk.FilePath)
	if err != nil || rel == "." || !filepath.IsLocal(rel) || filepath.Base(rel) != rel {
		return fmt.Errorf("%w: invalid media path", errWriteAudio)
	}
	same, err := audioFileMatches(chunk.FilePath, data)
	if same {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %w", errWriteAudio, err)
	}
	if _, _, err := writeAtomicAudioFile(filepath.Dir(chunk.FilePath), filepath.Base(chunk.FilePath), data); err != nil {
		return fmt.Errorf("%w: %w", errWriteAudio, err)
	}
	if chunk.ASRStatus == "pending_offline" {
		if err := s.deps.Repo.UpdateAudioChunkStatus(ctx, chunk.ID, "saved"); err != nil {
			return err
		}
		chunk.ASRStatus = "saved"
	}
	return nil
}

// RecoverRecordedAudio is used before Core announces readiness. Recovery also
// runs at resume in case a local commit failed while this process was alive.
func (s *Server) RecoverRecordedAudio(ctx context.Context) error {
	s.storageFilesMu.Lock()
	defer s.storageFilesMu.Unlock()
	return s.recoverRecordedAudio(ctx, "")
}

// The caller holds storageFilesMu.
func (s *Server) recoverRecordedAudio(ctx context.Context, lectureID string) error {
	dir := s.recordingCommitDir()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var result error
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return errors.Join(result, err)
		}
		fields := recordingStagePattern.FindStringSubmatch(entry.Name())
		if fields == nil || lectureID != "" && fields[1] != lectureID {
			continue
		}
		if err := s.replayRecordedAudio(ctx, filepath.Join(dir, entry.Name()), fields); err != nil {
			result = errors.Join(result, fmt.Errorf("could not recover recording %s sequence %s: %w", fields[1], fields[2], err))
		}
	}
	return result
}

func (s *Server) replayRecordedAudio(ctx context.Context, path string, fields []string) error {
	seq, errSeq := strconv.Atoi(fields[2])
	start, errStart := strconv.ParseInt(fields[3], 10, 64)
	end, errEnd := strconv.ParseInt(fields[4], 10, 64)
	if errSeq != nil || errStart != nil || errEnd != nil || end < start {
		return errors.New("invalid recording position")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() < 12 || info.Size() > maxRecordingChunkBytes {
		return errors.New("invalid recording file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	ext, _, ok := asr.DetectAudioContentType(data)
	if !ok || ext != fields[9] || hex.EncodeToString(sum[:]) != fields[6] {
		return errors.New("recording checksum or content type does not match")
	}
	chunk, err := s.commitRecordedAudio(ctx, repo.AudioChunk{LectureID: fields[1], SeqIndex: seq,
		StartMS: start, EndMS: end, TranslationPending: fields[5] == "true", CaptureID: fields[7], AudioLocalOnly: fields[8] == "true"}, ext, data)
	if err == nil && chunk.ASRStatus == "saved" {
		notifyAudioWorker(s.audioAvailable)
	}
	return err
}
