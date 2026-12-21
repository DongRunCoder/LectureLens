package server

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestConcurrentDeletionPreservesSharedOriginal(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "deletion.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	worker := &stubDocWorker{}
	srv := New(Dependencies{Store: store, Repo: r, DocWorker: worker, DataDir: dir, Token: "test-deletion"})
	course, err := r.CreateCourse(ctx, "MATH", "Algebra", "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := r.CreateCourse(ctx, "STAT", "Statistics", "")
	if err != nil {
		t.Fatal(err)
	}
	first, err := r.CreateLecture(ctx, course.ID, "First lecture", "live")
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.CreateLecture(ctx, course.ID, "Second lecture", "live")
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, contentType string, body *bytes.Buffer) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1"+path, body)
		req.Header.Set("Authorization", "Bearer test-deletion")
		req.Header.Set("Content-Type", contentType)
		out := httptest.NewRecorder()
		srv.Handler().ServeHTTP(out, req)
		return out
	}
	upload := func(courseID, lectureID, docType string, want int) repo.Document {
		t.Helper()
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		_ = writer.WriteField("lecture_id", lectureID)
		_ = writer.WriteField("doc_type", docType)
		file, _ := writer.CreateFormFile("file", "shared.pdf")
		_, _ = file.Write([]byte("%PDF-1.4\n% shared fixture"))
		_ = writer.Close()
		res := request(http.MethodPost, "/courses/"+courseID+"/documents", writer.FormDataContentType(), &body)
		if res.Code != want {
			t.Fatalf("upload: got %d want %d: %s", res.Code, want, res.Body)
		}
		var parsed struct{ Document repo.Document }
		if err := json.Unmarshal(res.Body.Bytes(), &parsed); err != nil {
			t.Fatal(err)
		}
		return parsed.Document
	}
	a := upload(course.ID, first.ID, "slides", http.StatusCreated)
	aAgain := upload(course.ID, first.ID, "slides", http.StatusOK)
	b := upload(course.ID, second.ID, "slides", http.StatusCreated)
	homework := upload(course.ID, "", "homework", http.StatusCreated)
	_ = upload(other.ID, first.ID, "slides", http.StatusBadRequest)
	if a.ID != aAgain.ID || b.ID == a.ID || homework.ID == a.ID || b.LectureID != second.ID ||
		a.FilePath != b.FilePath || homework.FilePath != a.FilePath || worker.calls != 1 {
		t.Fatalf("logical associations or file reuse incorrect: %+v %+v %+v; %d worker calls", a, b, homework, worker.calls)
	}
	res := request(http.MethodGet, "/lectures/"+second.ID+"/review?document_id="+a.ID, "", new(bytes.Buffer))
	if res.Code != http.StatusBadRequest {
		t.Fatalf("review accepted a document from another lecture: %d %s", res.Code, res.Body)
	}
	chunk, err := srv.persistAudioChunk(ctx, repo.AudioChunk{LectureID: first.ID, SeqIndex: 0, EndMS: 1000}, ".wav", []byte("disposable audio fixture"))
	if err != nil {
		t.Fatal(err)
	}
	image, _, err := writeAtomicAudioFile(srv.snapshotsDir(first.ID), "board.png", []byte("disposable image fixture"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.CreateSnapshot(ctx, repo.Snapshot{LectureID: first.ID, ImagePath: image}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.InsertTranscriptSegments(ctx, first.ID, []repo.TranscriptSegment{{StartMS: 0, EndMS: 1000, RawText: "deletion transcript fixture"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.CreateJob(ctx, "ppt_repair", first.ID+":"+a.ID, 2); err != nil {
		t.Fatal(err)
	}
	lectureURL := "/lectures/" + first.ID
	courseURL := "/courses/" + course.ID
	if res := request(http.MethodPost, lectureURL+"/live/start", "", new(bytes.Buffer)); res.Code != http.StatusOK {
		t.Fatalf("start: %d %s", res.Code, res.Body)
	}
	for _, path := range []string{courseURL, lectureURL} {
		if res := request(http.MethodDelete, path, "", new(bytes.Buffer)); res.Code != http.StatusConflict {
			t.Fatalf("delete during recording: %d %s", res.Code, res.Body)
		}
	}
	if res := request(http.MethodPost, lectureURL+"/live/stop", "", new(bytes.Buffer)); res.Code != http.StatusOK {
		t.Fatalf("stop: %d %s", res.Code, res.Body)
	}
	pendingDir := filepath.Join(dir, "recording-pending")
	if err := os.MkdirAll(pendingDir, 0o700); err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(pendingDir, "fixture.json")
	if err := os.WriteFile(pending, []byte(`{"lectureId":"`+first.ID+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if res := request(http.MethodDelete, lectureURL, "", new(bytes.Buffer)); res.Code != http.StatusConflict || !strings.Contains(res.Body.String(), "recording_pending") {
		t.Fatalf("delete with pending recording: %d %s", res.Code, res.Body)
	}
	if err := os.Remove(pending); err != nil {
		t.Fatal(err)
	}
	for _, staged := range []string{
		filepath.Join(pendingDir, first.ID+"~4.5000.6000.abcdef.json"),
		filepath.Join(pendingDir, first.ID+"~4.draft"),
		filepath.Join(pendingDir, first.ID+"~4.draft-abcdef.tmp"),
		filepath.Join(pendingDir, "core", first.ID+"~4.5000.6000.false."+strings.Repeat("a", 64)+".wav"),
	} {
		if err := os.WriteFile(staged, []byte(`{"truncated`), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{lectureURL, courseURL} {
			if res := request(http.MethodDelete, path, "", new(bytes.Buffer)); res.Code != http.StatusConflict || !strings.Contains(res.Body.String(), "recording_pending") {
				t.Fatalf("delete with damaged pending recording %s: %d %s", filepath.Base(staged), res.Code, res.Body)
			}
		}
		if err := os.Remove(staged); err != nil {
			t.Fatal(err)
		}
	}
	deleteConcurrently := func(paths ...string) {
		t.Helper()
		codes := make(chan int, len(paths))
		start := make(chan struct{})
		for _, path := range paths {
			go func() {
				<-start
				codes <- request(http.MethodDelete, path, "", new(bytes.Buffer)).Code
			}()
		}
		close(start)
		got := make([]int, len(paths))
		for i := range got {
			got[i] = <-codes
		}
		slices.Sort(got)
		if !slices.Equal(got, []int{200, 200, 404, 404}) {
			t.Fatalf("unexpected results of parallel deletions: %v", got)
		}
	}
	docURL := "/documents/" + homework.ID
	deleteConcurrently(lectureURL, docURL, lectureURL, docURL)
	for _, file := range []string{chunk.FilePath, image} {
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatalf("deleted lecture file remains: %s (%v)", file, err)
		}
	}
	if _, err := os.Stat(b.FilePath); err != nil {
		t.Fatalf("shared original for second lecture was removed: %v", err)
	}
	for _, check := range []struct {
		query, value string
	}{
		{`SELECT count(*) FROM documents WHERE id=?`, a.ID},
		{`SELECT count(*) FROM document_pages_fts WHERE document_id=?`, a.ID},
		{`SELECT count(*) FROM transcript_fts WHERE lecture_id=?`, first.ID},
		{`SELECT count(*) FROM jobs WHERE target_id=?`, first.ID + ":" + a.ID},
	} {
		var count int
		if err := store.DB().QueryRow(check.query, check.value).Scan(&count); err != nil || count != 0 {
			t.Fatalf("residual state: %s returned %d (%v)", check.query, count, err)
		}
	}
	if res := request(http.MethodDelete, courseURL, "", new(bytes.Buffer)); res.Code != http.StatusOK {
		t.Fatalf("delete course: %d %s", res.Code, res.Body)
	}
	if _, err := os.Stat(b.FilePath); !os.IsNotExist(err) {
		t.Fatalf("last reference removed but original still exists: %v", err)
	}
}

func TestFileDeletionQueueResumesAfterRestart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	filename := filepath.Join(dir, "deletion.db")
	store, err := db.Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "TEMP", "Temporary", "")
	if err != nil {
		t.Fatal(err)
	}
	server := New(Dependencies{Store: store, Repo: r, DataDir: dir})
	path, _, err := writeAtomicAudioFile(server.docsDir(course.ID), "example.pdf", []byte("document"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.CreateDocumentWithPages(ctx, repo.Document{CourseID: course.ID, Title: "Example", DocType: "slides", FilePath: path}, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteCourse(ctx, course.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("file should remain until queued cleanup: %v", err)
	}
	store, err = db.Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	server = New(Dependencies{Store: store, DataDir: dir})
	background, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.runFileDeletionRecovery(background)
	}()
	defer func() { cancel(); <-done }()
	deadline := time.After(4 * time.Second)
	for {
		paths, err := server.deps.Repo.ListPendingFileDeletions(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(paths) == 0 {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("cleanup did not consume queued files: %v", paths)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("background cleanup didn't remove file: %v", err)
	}
}
