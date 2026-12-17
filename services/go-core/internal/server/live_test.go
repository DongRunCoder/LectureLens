package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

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

	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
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
	ts := httptest.NewServer(api.Handler())
	defer ts.Close()

	doReq := func(method, path string, body []byte, contentType string) *http.Response {
		req, _ := http.NewRequest(method, ts.URL+path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer tok-123")
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := http.DefaultClient.Do(req)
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
	if upResp.StatusCode != http.StatusOK || upOut.ASRMode != "cloud" || len(upOut.Segments) != 1 {
		t.Fatalf("chunk upload failed: status=%d out=%+v", upResp.StatusCode, upOut)
	}
	if upOut.Segments[0].ZhTranslation != "特征值表示缩放因子。" {
		t.Fatalf("expected bilingual zh translation, got %+v", upOut.Segments[0])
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
	vttResp := doReq(http.MethodPost, "/api/v1/lectures/"+lec.ID+"/import-transcript", vttPayload, "application/json")
	vttResp.Body.Close()
	if vttResp.StatusCode != http.StatusCreated {
		t.Fatalf("vtt import failed: %d", vttResp.StatusCode)
	}
}
