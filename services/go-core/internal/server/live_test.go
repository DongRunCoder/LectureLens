package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func makeTinyWAV() []byte {
	// Valid 44-byte WAV RIFF/WAVE header + 16 bytes of silent PCM.
	buf := bytes.NewBuffer(nil)
	buf.WriteString("RIFF")
	buf.Write([]byte{52, 0, 0, 0})
	buf.WriteString("WAVEfmt ")
	buf.Write([]byte{16, 0, 0, 0, 1, 0, 1, 0, 0x80, 0x3E, 0, 0, 0x00, 0x7D, 0, 0, 2, 0, 16, 0})
	buf.WriteString("data")
	buf.Write([]byte{16, 0, 0, 0})
	buf.Write(make([]byte, 16))
	return buf.Bytes()
}

func TestLiveAudioChunkASRTranslationRangeAndVTTImport(t *testing.T) {
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "live.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	asrRelease := make(chan struct{})
	var asrCalls atomic.Int32
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		asrCalls.Add(1)
		select {
		case <-asrRelease:
		case <-req.Context().Done():
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"metadata": map[string]any{"duration": 5.0},
			"results": map[string]any{
				"utterances": []map[string]any{
					{"start": 0.1, "end": 4.2, "transcript": "Eigenvalues represent scaling factors."},
				},
			},
		})
	}))
	defer cloudSrv.Close()

	dsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var reqBody struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&reqBody)
		var payload struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		}
		_ = json.Unmarshal([]byte(reqBody.Messages[1].Content), &payload)
		translations := make([]map[string]string, 0, len(payload.Items))
		for _, it := range payload.Items {
			translations = append(translations, map[string]string{"id": it.ID, "zh": "特征值表示缩放因子。"})
		}
		content, _ := json.Marshal(map[string]any{"translations": translations})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "deepseek-chat",
			"choices": []map[string]any{
				{"message": map[string]any{"content": string(content)}},
			},
			"usage": map[string]any{"prompt_tokens": 120, "prompt_cache_hit_tokens": 80, "completion_tokens": 30},
		})
	}))
	defer dsSrv.Close()

	r := repo.New(store)
	vault := secrets.NewVault()
	vault.Set(secrets.ProviderCloudASR, "dg-test")
	vault.Set(secrets.ProviderDeepSeek, "sk-test")

	api := New(Dependencies{
		Store:    store,
		Repo:     r,
		DeepSeek: llm.NewDeepSeekClient(dsSrv.URL, r),
		ASR:      asr.NewHybridRouter(cloudSrv.URL, nil, r),
		Vault:    vault,
		DataDir:  tmp,
		Token:    "tok-123",
	})
	defer startAudioTestWorker(t, api)()
	ts := httptest.NewServer(api.Handler())
	defer ts.Close()

	doReq := func(method, path string, body []byte, contentType string) *http.Response {
		req, _ := http.NewRequest(method, ts.URL+path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer tok-123")
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		return resp
	}

	// Create course & lecture.
	cResp := doReq(http.MethodPost, "/api/v1/courses", []byte(`{"code":"MATH 101","title":"Linear Algebra","term":"2026 Fall"}`), "application/json")
	var course repo.Course
	_ = json.NewDecoder(cResp.Body).Decode(&course)
	cResp.Body.Close()

	lResp := doReq(http.MethodPost, "/api/v1/courses/"+course.ID+"/lectures", []byte(`{"title":"Lecture 2"}`), "application/json")
	var lec repo.Lecture
	_ = json.NewDecoder(lResp.Body).Decode(&lec)
	lResp.Body.Close()

	// Subscribe SSE in background before starting live session.
	sseCtx, sseCancel := context.WithCancel(context.Background())
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/v1/live/stream", nil)
	sseReq.Header.Set("Authorization", "Bearer tok-123")
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil || sseResp.StatusCode != http.StatusOK {
		t.Fatalf("sse connect failed: err=%v status=%v", err, sseResp)
	}
	defer sseResp.Body.Close()
	sseLineCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(sseResp.Body)
		if sc.Scan() {
			sseLineCh <- sc.Text()
		}
	}()
	if line := <-sseLineCh; !strings.HasPrefix(line, "data: ") {
		t.Fatalf("expected SSE data line, got %q", line)
	}
	sseCancel()

	// Start live recording & upload 5s WAV audio chunk.
	startResp := doReq(http.MethodPost, "/api/v1/lectures/"+lec.ID+"/live/start", nil, "")
	startResp.Body.Close()
	if startResp.StatusCode != http.StatusOK {
		t.Fatalf("live start failed: %d", startResp.StatusCode)
	}

	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("seq_index", "0")
	_ = mw.WriteField("start_ms", "0")
	_ = mw.WriteField("end_ms", "5000")
	fw, _ := mw.CreateFormFile("audio", "chunk.wav")
	_, _ = fw.Write(makeTinyWAV())
	_ = mw.Close()

	upResp := doReq(http.MethodPost, "/api/v1/lectures/"+lec.ID+"/audio-chunks", mpBuf.Bytes(), mw.FormDataContentType())
	var upOut struct {
		Chunk    repo.AudioChunk          `json:"chunk"`
		ASRMode  string                   `json:"asr_mode"`
		Segments []repo.TranscriptSegment `json:"segments"`
	}
	_ = json.NewDecoder(upResp.Body).Decode(&upOut)
	upResp.Body.Close()
	if upResp.StatusCode != http.StatusOK || upOut.ASRMode != "queued" || len(upOut.Segments) != 0 {
		t.Fatalf("chunk upload failed: status=%d out=%+v", upResp.StatusCode, upOut)
	}
	if wav, err := os.ReadFile(upOut.Chunk.FilePath); err != nil || !bytes.Equal(wav, makeTinyWAV()) {
		t.Fatalf("upload ACK before audio was durable: %v", err)
	}
	retry := doReq(http.MethodPost, "/api/v1/lectures/"+lec.ID+"/audio-chunks", mpBuf.Bytes(), mw.FormDataContentType())
	var repeated struct{ Chunk repo.AudioChunk }
	_ = json.NewDecoder(retry.Body).Decode(&repeated)
	retry.Body.Close()
	if retry.StatusCode != http.StatusOK || repeated.Chunk.ID != upOut.Chunk.ID {
		t.Fatalf("same upload did not receive the original chunk: status=%d chunk=%+v", retry.StatusCode, repeated.Chunk)
	}
	conflictingWAV := append([]byte(nil), mpBuf.Bytes()...)
	pcmAt := bytes.Index(conflictingWAV, makeTinyWAV())
	conflictingWAV[pcmAt+59] = 1
	conflict := doReq(http.MethodPost, "/api/v1/lectures/"+lec.ID+"/audio-chunks", conflictingWAV, mw.FormDataContentType())
	conflict.Body.Close()
	if conflict.StatusCode != http.StatusConflict {
		t.Fatalf("different audio reused a sequence: status=%d", conflict.StatusCode)
	}
	close(asrRelease)
	waitForAudioState(t, func() bool {
		segs, _ := r.ListChunkTranscriptSegments(context.Background(), upOut.Chunk.ID)
		return len(segs) == 1 && segs[0].ZhTranslation == "特征值表示缩放因子。"
	})
	if asrCalls.Load() != 1 {
		t.Fatalf("replayed upload made %d ASR calls", asrCalls.Load())
	}

	// Verify HTTP Range audio playback.
	rangeReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/lectures/"+lec.ID+"/audio/"+upOut.Chunk.ID, nil)
	rangeReq.Header.Set("Authorization", "Bearer tok-123")
	rangeReq.Header.Set("Range", "bytes=0-15")
	rangeResp, err := http.DefaultClient.Do(rangeReq)
	if err != nil || rangeResp.StatusCode != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content for range playback, got %v err=%v", rangeResp, err)
	}
	rangeResp.Body.Close()

	// Verify VTT import endpoint.
	vttPayload, _ := json.Marshal(map[string]any{
		"content":   "WEBVTT\n\n00:00:10.000 --> 00:00:14.000\nDeterminant equals product of eigenvalues.\n",
		"translate": false,
	})
	blocked := doReq(http.MethodPost, "/api/v1/lectures/"+lec.ID+"/import-transcript", vttPayload, "application/json")
	blocked.Body.Close()
	if blocked.StatusCode != 409 {
		t.Fatalf("expected recording conflict: %d", blocked.StatusCode)
	}
	stop := doReq(http.MethodPost, "/api/v1/lectures/"+lec.ID+"/live/stop", nil, "")
	stop.Body.Close()
	if stop.StatusCode != 200 {
		t.Fatal(stop.StatusCode)
	}
	vttResp := doReq(http.MethodPost, "/api/v1/lectures/"+lec.ID+"/import-transcript", vttPayload, "application/json")
	vttResp.Body.Close()
	if vttResp.StatusCode != http.StatusCreated {
		t.Fatalf("vtt import failed: %d", vttResp.StatusCode)
	}
}

func TestAudioQueueRecoversSavedAndOfflineChunksAfterRestart(t *testing.T) {
	ctx := context.Background()
	path := t.TempDir()
	dbPath := filepath.Join(path, "live.db")
	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	r := repo.New(store)
	course, err := r.CreateCourse(ctx, "MATH 10", "Math", "")
	if err != nil {
		t.Fatal(err)
	}
	lecture, err := r.CreateLecture(ctx, course.ID, "Week 1", "live")
	if err != nil {
		t.Fatal(err)
	}
	seed := func(seq int, status string) repo.AudioChunk {
		t.Helper()
		file, sha, err := writeAtomicAudioFile(filepath.Join(path, "media", lecture.ID), fmt.Sprintf("legacy-%d.wav", seq), makeTinyWAV())
		if err != nil {
			t.Fatal(err)
		}
		start := int64(seq * 5000)
		chunk, err := r.UpsertAudioChunk(ctx, repo.AudioChunk{
			LectureID: lecture.ID, SeqIndex: seq, StartMS: start, EndMS: start + 5000,
			FilePath: file, ASRStatus: status, SHA256: sha,
		})
		if err != nil {
			t.Fatal(err)
		}
		return chunk
	}
	seed(1, "saved")
	seed(4, "pending_offline")
	legacy := seed(5, "saved")
	if _, err := r.InsertTranscriptSegments(ctx, lecture.ID, []repo.TranscriptSegment{{
		ChunkID: legacy.ID, StartMS: legacy.StartMS, EndMS: legacy.EndMS, RawText: "Already written by the previous process.",
	}}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r = repo.New(store)
	var asrCalls atomic.Int32
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		asrCalls.Add(1)
		_, _ = w.Write([]byte(`{"results":{"utterances":[{"start":0.1,"end":1.0,"transcript":"Recovered from the durable queue."}]}}`))
	}))
	defer cloud.Close()
	vault := secrets.NewVault()
	vault.Set(secrets.ProviderCloudASR, "test-only")
	api := New(Dependencies{Store: store, Repo: r, ASR: asr.NewHybridRouter(cloud.URL, nil, r), Vault: vault, DataDir: path})
	defer startAudioTestWorker(t, api)()

	waitForAudioState(t, func() bool {
		chunks, _ := r.ListAudioChunks(ctx, lecture.ID)
		return len(chunks) == 3 && chunks[0].ASRStatus == "done" && chunks[1].ASRStatus == "done" && chunks[2].ASRStatus == "done"
	})
	segments, err := r.ListTranscriptSegments(ctx, lecture.ID)
	if err != nil || len(segments) != 3 || segments[2].RawText != "Already written by the previous process." || asrCalls.Load() != 2 {
		t.Fatalf("recovery inserted duplicates or lost audio: segments=%+v, asr_calls=%d, err=%v", segments, asrCalls.Load(), err)
	}
	next, err := r.NextAudioChunkIndex(ctx, lecture.ID)
	if err != nil || next != 6 {
		t.Fatalf("resume must use max index plus one: next=%d err=%v", next, err)
	}
}

func startAudioTestWorker(t *testing.T, api *Server) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		api.RunAudioProcessing(ctx)
	}()
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("audio worker did not stop")
		}
	}
}

func waitForAudioState(t *testing.T, reached func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if reached() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("audio worker did not reach expected state")
}

func captureCommand(t *testing.T, api *Server, id, action, body string, code int) LiveSessionState {
	t.Helper()
	req := httptest.NewRequest("POST", "/api/v1/lectures/"+id+"/live/"+action, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer fixture")
	res := httptest.NewRecorder()
	api.Handler().ServeHTTP(res, req)
	var live LiveSessionState
	if res.Code != code || json.Unmarshal(res.Body.Bytes(), &live) != nil {
		t.Fatal(action, res.Code, res.Body)
	}
	return live
}
func TestCaptureLocalBeforeHandshakeSurvivesRestart(t *testing.T) {
	api, r, lec := isolatedRecording(t)
	var calls atomic.Int32
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { calls.Add(1); w.WriteHeader(401) }))
	defer cloud.Close()
	api.deps.Vault.Set(secrets.ProviderCloudASR, "fixture")
	ctx := t.Context()
	start := captureCommand(t, api, lec.ID, "start", `{"audio_local_only":true,"capture_id":"first"}`, 200)
	if !start.AudioLocalOnly || !start.TextCloudAllowed || start.CaptureID != "first" {
		t.Fatal(start)
	}
	if yes, e := r.LocalASROnly(ctx, lec.ID, 0, 5000); e != nil || !yes {
		t.Fatal("selection lost before ASR", e)
	}
	if again := captureCommand(t, api, lec.ID, "start", "", 200); again.CaptureID != start.CaptureID || !again.AudioLocalOnly {
		t.Fatal(again)
	}
	captureCommand(t, api, lec.ID, "start", `{"capture_id":"foreign"}`, 409)
	if _, e := r.RecoverInterruptedLectures(ctx); e != nil {
		t.Fatal(e)
	}
	restarted := New(Dependencies{Store: api.deps.Store, Repo: r, DataDir: api.deps.DataDir, Token: "fixture", Vault: api.deps.Vault, ASR: asr.NewHybridRouter(cloud.URL, nil, r)})
	c, e := restarted.persistAudioChunk(ctx, repo.AudioChunk{LectureID: lec.ID, CaptureID: "first", SeqIndex: 0, EndMS: 5000}, ".wav", makeTinyWAV())
	if e != nil || !c.AudioLocalOnly || c.CaptureID != "first" {
		t.Fatal(c, e)
	}
	captureCommand(t, restarted, lec.ID, "start", `{"capture_id":"second","audio_local_only":false}`, 200)
	captureCommand(t, restarted, lec.ID, "stop", `{"capture_id":"first"}`, 409)
	if _, _, e = restarted.processAudioChunk(ctx, c); e != nil || calls.Load() != 0 {
		t.Fatal("private audio reached cloud", calls.Load(), e)
	}
}
func TestCapturePauseTailAndStop(t *testing.T) {
	api, _, lec := isolatedRecording(t)
	live := captureCommand(t, api, lec.ID, "start", `{"provider":"local_vad"}`, 200)
	if !live.AudioLocalOnly || live.CaptureID == "" {
		t.Fatal(live)
	}
	for range 2 {
		if p := captureCommand(t, api, lec.ID, "pause", `{"duration_ms":1200}`, 200); !p.Active || !p.Paused {
			t.Fatal(p)
		}
	}
	c := repo.AudioChunk{CaptureID: live.CaptureID, LectureID: lec.ID, SeqIndex: 0, EndMS: 1200}
	if _, err := api.persistAudioChunk(t.Context(), c, ".wav", makeTinyWAV()); err != nil {
		t.Fatal("tail", err)
	}
	c.StartMS, c.EndMS, c.SeqIndex = 1200, 2200, 1
	if _, err := api.persistAudioChunk(t.Context(), c, ".wav", makeTinyWAV()); err == nil {
		t.Fatal("accepted paused audio")
	}
	for range 2 {
		if st := captureCommand(t, api, lec.ID, "resume", "", 200); st.Paused || !st.AudioLocalOnly {
			t.Fatal(st)
		}
	}
	if _, err := api.persistAudioChunk(t.Context(), c, ".wav", makeTinyWAV()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if st := captureCommand(t, api, lec.ID, "stop", "", 200); st.Paused || st.Active {
			t.Fatal(st)
		}
	}
}
