package server

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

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

type splitFixture struct{ calls int }

func (w *splitFixture) PostJSONWithHeaders(_ context.Context, path string, payload any, _ map[string]string, out any) error {
	if path != "/v1/asr/split" {
		return fmt.Errorf("wrong path")
	}
	w.calls++
	req := payload.(map[string]any)
	file := req["audio_path"].(string)
	base := strings.TrimSuffix(file, filepath.Ext(file))
	for i, ms := range []int{30000, 500} {
		if err := os.WriteFile(fmt.Sprintf("%s-%v-%d.wav", base, req["generation"], i), importWAV(ms), 0600); err != nil {
			return err
		}
	}
	return json.Unmarshal([]byte(`{"sample_rate":16000,"sample_count":488000,"slices":[{"start_sample":0,"end_sample":480000},{"start_sample":480000,"end_sample":488000}]}`), out)
}

func TestMediaJobReplayAndSampleManifest(t *testing.T) {
	api, r, l := isolatedRecording(t)
	worker := &splitFixture{}
	api.deps.DocWorker = worker
	ctx := t.Context()
	if err := r.UpdateLectureState(ctx, l.ID, "recorded", 1234); err != nil {
		t.Fatal(err)
	}
	source := importWAV(30500)
	upload := func() map[string]any {
		buf := new(bytes.Buffer)
		f := multipart.NewWriter(buf)
		writer, _ := f.CreateFormFile("audio", "sample.wav")
		_, _ = writer.Write(source)
		_ = f.WriteField("request_id", "same")
		_ = f.WriteField("audio_local_only", "true")
		_ = f.Close()
		req := httptest.NewRequest("POST", "/api/v1/lectures/"+l.ID+"/import-media", buf)
		req.Header.Set("Authorization", "Bearer fixture")
		req.Header.Set("Content-Type", f.FormDataContentType())
		res := httptest.NewRecorder()
		api.Handler().ServeHTTP(res, req)
		if res.Code != 202 {
			t.Fatalf("%d %s", res.Code, res.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		return out
	}
	out := upload()
	id := out["job_id"].(string)
	if _, err := r.ClaimJob(ctx, id, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := r.RecoverInterruptedLectures(ctx); err != nil {
		t.Fatal(err)
	}
	api.processMedia(ctx, id)
	if got := upload(); got["job_id"] != id {
		t.Fatal(got)
	}
	api.processMedia(ctx, id)
	j, err := r.GetJob(ctx, id)
	if err != nil || j.State != "done" || worker.calls != 1 {
		t.Fatal(j, err)
	}
	chunks, err := r.ListAudioChunks(ctx, l.ID)
	if err != nil || len(chunks) != 2 || chunks[0].StartMS != 1234 || chunks[0].EndMS != 31234 || chunks[1].EndMS != 31734 || chunks[1].StartMS != chunks[0].EndMS || !chunks[1].AudioLocalOnly {
		t.Fatal(chunks, err)
	}
	req := httptest.NewRequest("GET", "/api/v1/lectures/"+l.ID+"/audio/"+j.ResultRef, nil)
	req.Header.Set("Authorization", "Bearer fixture")
	req.Header.Set("Range", "bytes=0-97")
	res := httptest.NewRecorder()
	api.Handler().ServeHTTP(res, req)
	if res.Code != 206 || !bytes.Equal(res.Body.Bytes(), source[:98]) || res.Header().Get("X-Audio-Start-Ms") != "1234" {
		t.Fatal(res.Code, res.Header())
	}
}

func TestLegacyLongImportReturnsOriginalAndSplits(t *testing.T) {
	api, r, l := isolatedRecording(t)
	api.deps.DocWorker = &splitFixture{}
	buf := new(bytes.Buffer)
	form := multipart.NewWriter(buf)
	file, _ := form.CreateFormFile("audio", "sample.wav")
	_, _ = file.Write(importWAV(30500))
	_ = form.Close()
	req := httptest.NewRequest("POST", "/api/v1/lectures/"+l.ID+"/import-audio", buf)
	req.Header.Set("Authorization", "Bearer fixture")
	req.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()
	api.Handler().ServeHTTP(w, req)
	var out struct{ Chunk repo.AudioChunk }
	if json.Unmarshal(w.Body.Bytes(), &out) != nil || w.Code != 201 || out.Chunk.EndMS != 30500 || out.Chunk.ID == "" {
		t.Fatal(w.Code, w.Body.String())
	}
	if parts, err := r.ListAudioChunks(t.Context(), l.ID); err != nil || len(parts) != 2 {
		t.Fatal(parts, err)
	}
}

func TestMediaIngressLimits(t *testing.T) {
	api, _, l := isolatedRecording(t)
	for _, item := range []struct {
		path string
		size int64
	}{{"import-audio", 101 << 20}, {"import-media", 3 << 30}} {
		req := httptest.NewRequest("POST", "/api/v1/lectures/"+l.ID+"/"+item.path, nil)
		req.Header.Set("Authorization", "Bearer fixture")
		req.Header.Set("Prefer", "respond-async")
		req.ContentLength = item.size
		res := httptest.NewRecorder()
		api.Handler().ServeHTTP(res, req)
		if res.Code != 413 {
			t.Fatal(item.path, res.Code)
		}
	}
}
