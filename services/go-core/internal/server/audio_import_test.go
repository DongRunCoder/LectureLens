package server

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func importWAV(durationMS int) []byte {
	audio := append(makeTinyWAV()[:44:44], make([]byte, durationMS*32)...)
	binary.LittleEndian.PutUint32(audio[4:8], uint32(len(audio)-8))
	binary.LittleEndian.PutUint32(audio[40:44], uint32(len(audio)-44))
	return audio
}

func TestCorrectLegacyImportedTimelineOnlyFromReadableOriginals(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "legacy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "LEGACY", "Legacy imports", "")
	if err != nil {
		t.Fatal(err)
	}
	lecture, err := r.CreateLecture(ctx, course.ID, "Legacy existing", "live")
	if err != nil {
		t.Fatal(err)
	}
	s := New(Dependencies{Store: store, Repo: r, DataDir: dir})
	for i, duration := range []int{12000, 7700} {
		filename, _, err := writeAtomicAudioFile(s.mediaDir(lecture.ID), []string{"import-00000.wav", "import-00001.wav"}[i], importWAV(duration))
		if err != nil {
			t.Fatal(err)
		}
		chunk, err := r.UpsertAudioChunk(ctx, repo.AudioChunk{LectureID: lecture.ID, SeqIndex: i, EndMS: 5000, FilePath: filename})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.InsertTranscriptSegments(ctx, lecture.ID, []repo.TranscriptSegment{{
			ChunkID: chunk.ID, StartMS: 900, EndMS: 2000, RawText: "time relative to source",
		}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.correctLegacyAudioTimeline(ctx, lecture); err != nil {
		t.Fatal(err)
	}
	chunks, err := r.ListAudioChunks(ctx, lecture.ID)
	if err != nil || len(chunks) != 2 || chunks[0].EndMS != 12000 || chunks[1].StartMS != 12000 || chunks[1].EndMS != 19700 {
		t.Fatalf("legacy audio was not corrected: %+v, err=%v", chunks, err)
	}
	segments, err := r.ListChunkTranscriptSegments(ctx, chunks[1].ID)
	if err != nil || len(segments) != 1 || segments[0].StartMS != 12900 || segments[0].EndMS != 14000 {
		t.Fatalf("legacy subtitle should move with its source: %+v, err=%v", segments, err)
	}
	lec, err := r.GetLecture(ctx, lecture.ID)
	if err != nil || lec.DurationMS != 19700 {
		t.Fatalf("legacy lecture length: %+v, err=%v", lec, err)
	}
}

func TestImportedAudioAppendsDecodedDurationAndResume(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "timeline.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "TIMELINE", "Isolated audio", "")
	if err != nil {
		t.Fatal(err)
	}
	lecture, err := r.CreateLecture(ctx, course.ID, "Existing transcript", "live")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.InsertTranscriptSegments(ctx, lecture.ID, []repo.TranscriptSegment{{StartMS: 0, EndMS: 1600, RawText: "existing segment"}}); err != nil {
		t.Fatal(err)
	}
	s := New(Dependencies{Store: store, Repo: r, DataDir: dir, Token: "fixture"})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	base := ts.URL + "/api/v1/lectures/" + lecture.ID
	request := func(method, suffix, contentType string, body io.Reader) (*http.Response, error) {
		req, err := http.NewRequest(method, base+suffix, body)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer fixture")
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		return ts.Client().Do(req)
	}
	importAudio := func(audio []byte) (*http.Response, error) {
		buf := new(bytes.Buffer)
		form := multipart.NewWriter(buf)
		file, err := form.CreateFormFile("audio", "fixture.wav")
		if err != nil {
			return nil, err
		}
		_, _ = file.Write(audio)
		_ = form.WriteField("translate", "false")
		_ = form.Close()
		return request(http.MethodPost, "/import-audio", form.FormDataContentType(), buf)
	}
	decodeChunk := func(res *http.Response) (repo.AudioChunk, string) {
		t.Helper()
		defer res.Body.Close()
		if res.StatusCode != http.StatusCreated {
			detail, _ := io.ReadAll(res.Body)
			t.Fatalf("unexpected import HTTP %d: %s", res.StatusCode, detail)
		}
		var data struct {
			Chunk repo.AudioChunk `json:"chunk"`
			Mode  string          `json:"asr_mode"`
		}
		if err := json.NewDecoder(res.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
		return data.Chunk, data.Mode
	}
	firstAudio, secondAudio := importWAV(12000), importWAV(7600)
	first, err := importAudio(firstAudio)
	if err != nil {
		t.Fatal(err)
	}
	a, mode := decodeChunk(first)
	if a.StartMS != 1600 || a.EndMS != 13600 || mode != "offline_queued" {
		t.Fatalf("invalid first chunk: %+v mode=%q", a, mode)
	}
	second, err := importAudio(secondAudio)
	if err != nil {
		t.Fatal(err)
	}
	b, mode := decodeChunk(second)
	if b.StartMS != 13600 || b.EndMS != 21200 || b.SeqIndex != 1 || mode != "offline_queued" {
		t.Fatalf("invalid second chunk: %+v mode=%q", b, mode)
	}
	playback, err := request(http.MethodGet, "/audio/"+b.ID, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(playback.Body)
	_ = playback.Body.Close()
	if err != nil || playback.StatusCode != http.StatusOK || !bytes.Equal(content, secondAudio) || playback.Header.Get("X-Audio-Start-Ms") != "13600" {
		t.Fatalf("playback returned wrong audio or offset: HTTP=%d headers=%+v err=%v", playback.StatusCode, playback.Header, err)
	}
	broken, err := importAudio(firstAudio[:100])
	if err != nil {
		t.Fatal(err)
	}
	_ = broken.Body.Close()
	if broken.StatusCode != http.StatusBadRequest {
		t.Fatalf("truncated audio accepted: HTTP=%d", broken.StatusCode)
	}
	// Concurrent append requests assign one sequence each, with contiguous times.
	type result struct {
		res *http.Response
		err error
	}
	parallel := make(chan result, 2)
	for range 2 {
		go func() { res, err := importAudio(importWAV(3300)); parallel <- result{res, err} }()
	}
	var appended []repo.AudioChunk
	for range 2 {
		item := <-parallel
		if item.err != nil {
			t.Fatal(item.err)
		}
		chunk, _ := decodeChunk(item.res)
		appended = append(appended, chunk)
	}
	sort.Slice(appended, func(i, j int) bool { return appended[i].SeqIndex < appended[j].SeqIndex })
	if appended[0].StartMS != b.EndMS || appended[1].StartMS != appended[0].EndMS || appended[1].EndMS != 27800 {
		t.Fatalf("noncontiguous parallel imports: %+v", appended)
	}
	start, err := request(http.MethodPost, "/live/start", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var live LiveSessionState
	err = json.NewDecoder(start.Body).Decode(&live)
	_ = start.Body.Close()
	if err != nil || !live.Active || live.ElapsedMS != 27800 || live.NextSeqIndex != 4 {
		t.Fatalf("resume used wrong timeline: %+v, err=%v", live, err)
	}
	conflict, err := importAudio(firstAudio)
	if err != nil {
		t.Fatal(err)
	}
	_ = conflict.Body.Close()
	if conflict.StatusCode != http.StatusConflict {
		t.Fatalf("import during live capture returned HTTP %d", conflict.StatusCode)
	}
	stop, err := request(http.MethodPost, "/live/stop", "application/json", strings.NewReader(`{"duration_ms":27800}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = stop.Body.Close()
}
