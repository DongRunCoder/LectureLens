package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

// runFileDeletionRecovery retries removals that could not complete in their original request.
func (s *Server) runFileDeletionRecovery(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		s.storageFilesMu.Lock()
		s.flushFileDeletions(ctx)
		s.storageFilesMu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) storageDir() string {
	if s.deps.DataDir != "" {
		return s.deps.DataDir
	}
	return os.TempDir()
}

// flushFileDeletions runs with storageFilesMu held. New references and a last
// reference check followed by a removal cannot interleave on the same sidecar.
func (s *Server) flushFileDeletions(ctx context.Context) bool {
	paths, err := s.deps.Repo.ListPendingFileDeletions(ctx)
	if err != nil || len(paths) == 0 {
		return err != nil
	}
	base, err := filepath.Abs(s.storageDir())
	if err != nil {
		return true
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return true
	}
	defer root.Close()
	pending := false
	for _, filePath := range paths {
		if ctx.Err() != nil {
			return true
		}
		if err := s.deleteManagedFile(ctx, root, base, filePath); err != nil {
			pending = true
			continue
		}
		if err := s.deps.Repo.CompleteFileDeletion(ctx, filePath); err != nil {
			pending = true
		}
	}
	return pending
}

func managedMediaPath(base, filePath string) (string, string, bool) {
	absolute, err := filepath.Abs(filePath)
	if err != nil {
		return "", "", false
	}
	rel, err := filepath.Rel(base, absolute)
	if err != nil || !filepath.IsLocal(rel) {
		return "", "", false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 3 || (parts[0] != "media" && parts[0] != "docs" && parts[0] != "snapshots") {
		return "", "", false
	}
	return absolute, rel, true
}

func (s *Server) deleteManagedFile(ctx context.Context, root *os.Root, base, filePath string) error {
	absolute, rel, ok := managedMediaPath(base, filePath)
	if !ok {
		return nil
	}
	referenced, err := s.deps.Repo.MediaFileReferenced(ctx, filePath, absolute)
	if err != nil || referenced {
		return err
	}
	// A path to one of the managed directories may have been replaced since it was written.
	// Only remove a regular file inside the expected ordinary directories.
	scope := filepath.Dir(rel)
	for _, parent := range []string{filepath.Dir(scope), scope} {
		if st, err := root.Lstat(parent); err != nil || !st.IsDir() {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
	}
	if st, err := root.Lstat(rel); err != nil || !st.Mode().IsRegular() {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := root.Remove(rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// Empty per-course/lecture directories can be removed without touching other files.
	_ = root.Remove(scope)
	return nil
}

func (s *Server) discardUnreferencedUpload(ctx context.Context, filePath string) {
	base, err := filepath.Abs(s.storageDir())
	if err != nil {
		return
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return
	}
	defer root.Close()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	_ = s.deleteManagedFile(ctx, root, base, filePath)
}

func (s *Server) hasPendingRecording(lectureIDs map[string]bool) (bool, error) {
	if s.deps.DataDir == "" || len(lectureIDs) == 0 {
		return false, nil
	}
	dir := filepath.Join(s.deps.DataDir, "recording-pending")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		ext := filepath.Ext(entry.Name())
		if !entry.Type().IsRegular() || (ext != ".json" && ext != ".tmp" && ext != ".draft") {
			continue
		}
		// Current spool filenames retain the lecture even when the body is unreadable.
		if lectureID, _, indexed := strings.Cut(entry.Name(), "~"); indexed && lectureIDs[lectureID] {
			return true, nil
		}
		file, err := os.Open(filepath.Join(dir, entry.Name()))
		if errors.Is(err, fs.ErrNotExist) {
			continue // Electron may have finished its ACK and removed the file.
		}
		if err != nil {
			return false, err
		}
		var chunk struct {
			LectureID string `json:"lectureId"`
		}
		_ = json.NewDecoder(io.LimitReader(file, 3*1024*1024)).Decode(&chunk)
		_ = file.Close()
		if lectureIDs[chunk.LectureID] {
			return true, nil
		}
	}
	commits, err := os.ReadDir(s.recordingCommitDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	for _, entry := range commits {
		if lectureID, _, indexed := strings.Cut(entry.Name(), "~"); indexed && lectureIDs[lectureID] {
			return true, nil
		}
	}
	return false, nil
}

func (s *Server) deleteWithRecordingGuard(w http.ResponseWriter, r *http.Request, course bool) {
	s.storageFilesMu.Lock()
	defer s.storageFilesMu.Unlock()
	ctx := r.Context()
	id := r.PathValue("id")
	deleteEntity := s.deps.Repo.DeleteLecture
	lectureIDs := map[string]bool{id: true}
	if course {
		deleteEntity = s.deps.Repo.DeleteCourse
		lectures, err := s.deps.Repo.ListLectures(ctx, id)
		if err != nil {
			writeRepoError(w, err)
			return
		}
		lectureIDs = make(map[string]bool, len(lectures))
		for _, lecture := range lectures {
			lectureIDs[lecture.ID] = true
		}
	}
	if session := s.deps.Hub.Session(); session.Active && lectureIDs[session.LectureID] {
		writeRepoError(w, repo.ErrRecordingActive)
		return
	}
	pending, err := s.hasPendingRecording(lectureIDs)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if pending {
		writeError(w, http.StatusConflict, "recording_pending", "请等待录音分片完成落盘后再删除。")
		return
	}
	if err := deleteEntity(ctx, id); err != nil {
		writeRepoError(w, err)
		return
	}
	if session := s.deps.Hub.Session(); lectureIDs[session.LectureID] {
		s.deps.Hub.UpdateSession(func(st *LiveSessionState) {
			if lectureIDs[st.LectureID] {
				*st = LiveSessionState{}
			}
		})
	}
	s.writeDeletionResult(w)
}

func (s *Server) writeDeletionResult(w http.ResponseWriter) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pending := s.flushFileDeletions(ctx)
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true, "cleanup_pending": pending})
}
