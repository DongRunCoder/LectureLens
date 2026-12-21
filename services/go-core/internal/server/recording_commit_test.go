package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func isolatedRecording(t *testing.T) (*Server, *repo.Repository, repo.Lecture) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "recordings.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "RECORD", "Crash recovery fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	lecture, err := r.CreateLecture(ctx, course.ID, "Audio", "live")
	if err != nil {
		t.Fatal(err)
	}
	return New(Dependencies{Store: store, Repo: r, DataDir: dir, Token: "fixture"}), r, lecture
}

func resumeFixtureRecording(t *testing.T, s *Server, lectureID string) LiveSessionState {
	t.Helper()
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/lectures/"+lectureID+"/live/start", nil)
	request.Header.Set("Authorization", "Bearer fixture")
	s.Handler().ServeHTTP(response, request)
	var live LiveSessionState
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &live) != nil {
		t.Fatalf("resume failed (%d): %s", response.Code, response.Body.String())
	}
	return live
}

func TestResumeKeepsFiveSecondRecordingIdentity(t *testing.T) {
	s, r, lecture := isolatedRecording(t)
	ctx := context.Background()
	input := repo.AudioChunk{LectureID: lecture.ID, SeqIndex: 0, EndMS: 5000}
	audio := importWAV(4960) // rounded capture clock, not a historical import sentinel
	first, err := s.persistAudioChunk(ctx, input, ".wav", audio)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateLectureState(ctx, lecture.ID, "recorded", 5000); err != nil {
		t.Fatal(err)
	}
	live := resumeFixtureRecording(t, s, lecture.ID)
	if live.ElapsedMS != 5000 || live.NextSeqIndex != 1 {
		t.Fatalf("wrong resume position: %+v", live)
	}
	retry, err := s.persistAudioChunk(ctx, input, ".wav", audio)
	if err != nil || retry.ID != first.ID || retry.EndMS != 5000 {
		t.Fatalf("resume rewrote the committed identity: retry=%+v err=%v", retry, err)
	}
}

func TestLostAudioAckRewritesCorruptedOriginalBeforeAcknowledging(t *testing.T) {
	s, _, lecture := isolatedRecording(t)
	ctx := context.Background()
	input := repo.AudioChunk{LectureID: lecture.ID, SeqIndex: 0, EndMS: 4000}
	audio := importWAV(4000)
	first, err := s.persistAudioChunk(ctx, input, ".wav", audio)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := bytes.Clone(audio)
	corrupt[len(corrupt)-1] = 255
	if err := os.WriteFile(first.FilePath, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	retry, err := s.persistAudioChunk(ctx, input, ".wav", audio)
	if err != nil || retry.ID != first.ID {
		t.Fatalf("retry changed committed row: retry=%+v err=%v", retry, err)
	}
	media, err := os.ReadFile(first.FilePath)
	if err != nil || !bytes.Equal(media, audio) {
		t.Fatalf("retry acknowledged corrupt audio: err=%v", err)
	}
}

func TestResumePublishesInterruptedCoreRecordingBeforeAllocatingPosition(t *testing.T) {
	s, r, lecture := isolatedRecording(t)
	ctx := context.Background()
	audio := importWAV(240)
	stage := filepath.Join(s.storageDir(), "recording-pending", "core")
	if err := os.MkdirAll(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(stage, fmt.Sprintf("%s~0.0.240.false.%x.wav", lecture.ID, sha256.Sum256(audio)))
	if err := os.WriteFile(pending, audio, 0o600); err != nil {
		t.Fatal(err)
	}
	live := resumeFixtureRecording(t, s, lecture.ID)
	if live.ElapsedMS != 240 || live.NextSeqIndex != 1 {
		t.Fatalf("resume overlooked an interrupted Core commit: %+v", live)
	}
	committed, err := r.GetAudioChunkAtSequence(ctx, lecture.ID, 0)
	if err != nil || committed.EndMS != 240 {
		t.Fatalf("expected recovered chunk, got %+v / %v", committed, err)
	}
	retry, err := s.persistAudioChunk(ctx, repo.AudioChunk{LectureID: lecture.ID, SeqIndex: 0, EndMS: 240}, ".wav", audio)
	if err != nil || retry.ID != committed.ID {
		t.Fatalf("duplicate replay changed chunk: got %+v / %v", retry, err)
	}
	if _, err := os.Stat(pending); !os.IsNotExist(err) {
		t.Fatalf("committed staging was not reclaimed (%v)", err)
	}
}

func TestCoreProcessDeathAfterAudioPublicationRecoversExactClip(t *testing.T) {
	const childData = "LECTURE_LENS_TEST_CORE_RECORDING_DIR"
	const childLecture = "LECTURE_LENS_TEST_CORE_RECORDING_LECTURE"
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	audio := importWAV(240)
	if dir := os.Getenv(childData); dir != "" {
		store, err := db.Open(filepath.Join(dir, "recordings.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		s := New(Dependencies{Store: store, DataDir: dir})
		fmt.Println("ready")
		if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
			t.Fatal(err)
		}
		_, _ = s.persistAudioChunk(ctx, repo.AudioChunk{LectureID: os.Getenv(childLecture), SeqIndex: 0, EndMS: 240}, ".wav", audio)
		// The parent forcibly terminates the child after observing media publication.
		<-ctx.Done()
		return
	}

	s, repository, lecture := isolatedRecording(t)
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCoreProcessDeathAfterAudioPublicationRecoversExactClip$")
	child.Env = append(os.Environ(), childData+"="+s.storageDir(), childLecture+"="+lecture.ID)
	child.Stderr = os.Stderr
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatalf("child not ready: %q / %v", line, err)
	}
	connection, err := s.deps.Store.DB().Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if _, err := connection.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	defer connection.ExecContext(context.Background(), `ROLLBACK`)
	if _, err := stdin.Write([]byte("start\n")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.mediaDir(lecture.ID), fmt.Sprintf("chunk-00000-%x.wav", sha256.Sum256(audio)))
	waitForAudioState(t, func() bool {
		bytesOnDisk, _ := os.ReadFile(path)
		return bytes.Equal(bytesOnDisk, audio)
	})
	if _, err := repository.GetAudioChunkAtSequence(ctx, lecture.ID, 0); err != repo.ErrNotFound {
		t.Fatalf("unexpected DB state before crash: %v", err)
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err == nil {
		t.Fatal("child was not terminated")
	}
	if _, err := connection.ExecContext(ctx, `ROLLBACK`); err != nil {
		t.Fatal(err)
	}
	if err := s.RecoverRecordedAudio(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.RecoverRecordedAudio(ctx); err != nil {
		t.Fatal(err)
	}
	chunks, err := repository.ListAudioChunks(ctx, lecture.ID)
	if err != nil || len(chunks) != 1 || chunks[0].StartMS != 0 || chunks[0].EndMS != 240 || chunks[0].FilePath != path {
		t.Fatalf("unexpected recovery: %+v / %v", chunks, err)
	}
	if live := resumeFixtureRecording(t, s, lecture.ID); live.NextSeqIndex != 1 || live.ElapsedMS != 240 {
		t.Fatalf("unexpected resume after killed Core: %+v", live)
	}
}
