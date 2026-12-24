package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/gorilla/websocket"
)

type liveBailianFixture struct {
	cloudTerms chan []asr.BailianHotword
	readyVocab chan string
	finishes   chan struct{}
	wsClosed   chan struct{}
}

func serveBailianFixture(t *testing.T, disconnectAtFrame int) *liveBailianFixture {
	t.Helper()
	f := &liveBailianFixture{
		cloudTerms: make(chan []asr.BailianHotword, 2), readyVocab: make(chan string, 2),
		finishes: make(chan struct{}, 2), wsClosed: make(chan struct{}, 2),
	}
	var vocabularyMu sync.Mutex
	var vocabularyTerms []asr.BailianHotword
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-fixture-bailian-asr-key" {
			t.Errorf("fake cloud did not receive its Bailian test key")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/api/v1/services/audio/asr/customization" {
			var request struct {
				Model string `json:"model"`
				Input struct {
					Action string               `json:"action"`
					Model  string               `json:"target_model"`
					Prefix string               `json:"prefix"`
					Terms  []asr.BailianHotword `json:"vocabulary"`
				} `json:"input"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Model != "speech-biasing" {
				t.Errorf("unexpected vocabulary request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			output := map[string]any{}
			vocabularyMu.Lock()
			defer vocabularyMu.Unlock()
			switch request.Input.Action {
			case "list_vocabulary":
				output["vocabulary_list"] = []string{}
			case "create_vocabulary":
				if request.Input.Model != "fun-asr-realtime" {
					t.Errorf("hotwords target a different model: %q", request.Input.Model)
				}
				f.cloudTerms <- request.Input.Terms
				vocabularyTerms = request.Input.Terms
				output["vocabulary_id"] = "vocab-" + request.Input.Prefix + "-isolated"
			case "query_vocabulary":
				output = map[string]any{"target_model": "fun-asr-realtime", "vocabulary": vocabularyTerms, "status": "OK"}
			default:
				t.Errorf("unexpected vocabulary action %q", request.Input.Action)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"output": output})
			return
		}
		if r.URL.Path != "/api-ws/v1/inference" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		upgrader := websocket.Upgrader{}
		socket, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("fake upstream upgrade: %v", err)
			return
		}
		defer socket.Close()
		defer func() { f.wsClosed <- struct{}{} }()
		_ = socket.SetReadDeadline(time.Now().Add(8 * time.Second))
		var start struct {
			Header struct {
				TaskID string `json:"task_id"`
				Action string `json:"action"`
			} `json:"header"`
			Payload struct {
				Parameters struct {
					VocabularyID  string   `json:"vocabulary_id"`
					LanguageHints []string `json:"language_hints"`
				} `json:"parameters"`
			} `json:"payload"`
		}
		if err := socket.ReadJSON(&start); err != nil || start.Header.Action != "run-task" || len(start.Payload.Parameters.LanguageHints) > 0 {
			t.Errorf("unexpected upstream task opening: %+v %v", start, err)
			return
		}
		f.readyVocab <- start.Payload.Parameters.VocabularyID
		event := func(kind string, sentence map[string]any) error {
			return socket.WriteJSON(map[string]any{
				"header":  map[string]string{"task_id": start.Header.TaskID, "event": kind},
				"payload": map[string]any{"output": map[string]any{"sentence": sentence}},
			})
		}
		if err := event("task-started", nil); err != nil {
			return
		}
		var frames int
		for {
			kind, payload, err := socket.ReadMessage()
			if err != nil {
				return // Expected when the test revokes the connection's key.
			}
			if kind == websocket.TextMessage {
				if !bytes.Contains(payload, []byte(`"action":"finish-task"`)) {
					t.Error("unexpected upstream text message")
					return
				}
				f.finishes <- struct{}{}
				_ = event("task-finished", nil)
				return
			}
			if kind != websocket.BinaryMessage || len(payload) != 3200 {
				t.Errorf("unexpected PCM frame: type=%d size=%d", kind, len(payload))
				return
			}
			frames++
			if frames == disconnectAtFrame {
				return
			}
			switch frames {
			case 1:
				if err := event("result-generated", map[string]any{
					"sentence_id": 1, "begin_time": 0, "text": "这是 eye again value", "sentence_end": false,
				}); err != nil {
					return
				}
			case 13:
				if err := event("result-generated", map[string]any{
					"sentence_id": 1, "begin_time": 0, "end_time": 1230, "text": "这是 eye again value 和特徵值。", "sentence_end": true,
				}); err != nil {
					return
				}
			}
		}
	}))
	t.Cleanup(provider.Close)
	t.Setenv("BAILIAN_ASR_WS_URL", "ws"+strings.TrimPrefix(provider.URL, "http")+"/api-ws/v1/inference")
	t.Setenv("BAILIAN_ASR_API_BASE_URL", provider.URL)
	return f
}

func liveBailianSocket(t *testing.T, serverURL, lectureID string, hotwords bool) (*websocket.Conn, map[string]any) {
	t.Helper()
	path := "ws" + strings.TrimPrefix(serverURL, "http") + "/api/v1/lectures/" + lectureID + "/live/asr"
	dialer := websocket.Dialer{Subprotocols: []string{liveASRProtocol, "fixture"}, HandshakeTimeout: 3 * time.Second}
	socket, _, err := dialer.Dial(path, http.Header{"Origin": {"file://"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = socket.Close() })
	if err := socket.WriteJSON(map[string]any{"start_ms": 0, "hotwords": hotwords}); err != nil {
		t.Fatal(err)
	}
	_ = socket.SetReadDeadline(time.Now().Add(3 * time.Second))
	var status map[string]any
	if err := socket.ReadJSON(&status); err != nil {
		t.Fatal(err)
	}
	return socket, status
}

func uploadBailianRecording(t *testing.T, api *Server, lectureID string, seq, start, end int, wav []byte) repo.AudioChunk {
	t.Helper()
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	for key, value := range map[string]string{
		"seq_index": fmt.Sprint(seq), "start_ms": fmt.Sprint(start), "end_ms": fmt.Sprint(end), "translate": "false",
	} {
		if err := mw.WriteField(key, value); err != nil {
			t.Fatal(err)
		}
	}
	fw, err := mw.CreateFormFile("audio", "chunk.wav")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(wav); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/lectures/"+lectureID+"/audio-chunks", &form)
	request.Header.Set("Authorization", "Bearer fixture")
	request.Header.Set("Content-Type", mw.FormDataContentType())
	response := httptest.NewRecorder()
	api.Handler().ServeHTTP(response, request)
	var out struct{ Chunk repo.AudioChunk }
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &out) != nil || out.Chunk.ID == "" {
		t.Fatalf("durable WAV upload: HTTP %d %s", response.Code, response.Body.String())
	}
	if got, err := os.ReadFile(out.Chunk.FilePath); err != nil || !bytes.Equal(got, wav) {
		t.Fatalf("durable WAV changed: %v", err)
	}
	return out.Chunk
}

func setLiveBailianFixtureKey(t *testing.T, api *Server, key string) {
	t.Helper()
	workspace := "ll-fixture"
	payload, _ := json.Marshal(secrets.Patch{BailianASR: &key, BailianASRWorkspace: &workspace})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/secrets/sync", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer fixture")
	res := httptest.NewRecorder()
	api.Handler().ServeHTTP(res, req)
	if res.Code != http.StatusOK || !json.Valid(res.Body.Bytes()) {
		t.Fatalf("configure Bailian fixture: HTTP %d %s", res.Code, res.Body.String())
	}
}

func receiveBailianDraft(t *testing.T, stream <-chan []byte, accept func(liveASRDraft) bool) liveASRDraft {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case message := <-stream:
			var event struct {
				Type string       `json:"type"`
				Data liveASRDraft `json:"data"`
			}
			if json.Unmarshal(message, &event) == nil && event.Type == "asr_draft" && accept(event.Data) {
				return event.Data
			}
		case <-timer.C:
			t.Fatal("missing expected live ASR draft")
		}
	}
}

func sendBailianPCM(t *testing.T, socket *websocket.Conn, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if err := socket.WriteMessage(websocket.BinaryMessage, bytes.Repeat([]byte{80, 0, 176, 255}, 800)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLiveBailianFinalWaitsForDurableCrossChunkAudio(t *testing.T) {
	cloud := serveBailianFixture(t, 0)
	api, repository, lecture := isolatedRecording(t)
	setLiveBailianFixtureKey(t, api, "sk-fixture-bailian-asr-key")
	aliases := "eye again value|特徵值"
	if _, err := repository.UpsertGlossaryTermWithHint(t.Context(), lecture.CourseID, "eigenvalue", "特征值", "Linear algebra", &aliases); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(api.Handler())
	t.Cleanup(server.Close)
	path := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/v1/lectures/" + lecture.ID + "/live/asr"
	unauthenticated := websocket.Dialer{Subprotocols: []string{liveASRProtocol, "bad-token"}}
	if socket, res, err := unauthenticated.Dial(path, nil); err == nil || res == nil || res.StatusCode != http.StatusUnauthorized {
		if socket != nil {
			_ = socket.Close()
		}
		t.Fatalf("bad token negotiated a socket: response=%v err=%v", res, err)
	} else {
		_ = res.Body.Close()
	}
	inactive, status := liveBailianSocket(t, server.URL, lecture.ID, true)
	_ = inactive.Close()
	if status["type"] != "error" || len(cloud.readyVocab) != 0 {
		t.Fatalf("inactive recording reached cloud: %v", status)
	}
	resumeFixtureRecording(t, api, lecture.ID)
	workerDone := startAudioTestWorker(t, api)
	t.Cleanup(workerDone)
	events, unsubscribe := api.deps.Hub.Subscribe()
	t.Cleanup(unsubscribe)
	socket, status := liveBailianSocket(t, server.URL, lecture.ID, true)
	if status["type"] != "ready" || status["hotwords"] != true {
		t.Fatalf("stream not active with hotwords: %v", status)
	}
	if terms := <-cloud.cloudTerms; len(terms) != 2 || terms[0].Text != "eigenvalue" || terms[0].Lang != "en" || terms[1].Text != "特征值" || terms[1].Lang != "zh" {
		t.Fatalf("cloud did not receive course's canonical bilingual terms: %+v", terms)
	}
	if vocab := <-cloud.readyVocab; !strings.HasSuffix(vocab, "-isolated") {
		t.Fatalf("course vocabulary was not bound: %q", vocab)
	}
	sendBailianPCM(t, socket, 1)
	partial := receiveBailianDraft(t, events, func(d liveASRDraft) bool { return !d.Final && !d.Cleared })
	if partial.Text != "这是 eye again value" || partial.LectureID != lecture.ID {
		t.Fatalf("partial was corrected or attributed to wrong lecture: %+v", partial)
	}
	firstWAV := importWAV(1000)
	first := uploadBailianRecording(t, api, lecture.ID, 0, 0, 1000, firstWAV)
	sendBailianPCM(t, socket, 12)
	final := receiveBailianDraft(t, events, func(d liveASRDraft) bool { return d.Final })
	if final.SentenceID != partial.SentenceID || final.Text != "这是 eigenvalue 和特征值。" || final.EndMS != 1230 {
		t.Fatalf("incorrect final revision: %+v", final)
	}
	if got, err := repository.ListTranscriptSegments(t.Context(), lecture.ID); err != nil || len(got) != 0 {
		t.Fatalf("persisted cross-boundary sentence before its tail was durable: %+v %v", got, err)
	}
	secondWAV := importWAV(1000)
	uploadBailianRecording(t, api, lecture.ID, 1, 1000, 2000, secondWAV)
	sendBailianPCM(t, socket, 7)
	if err := socket.WriteJSON(map[string]string{"type": "finish"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-cloud.finishes:
	case <-time.After(3 * time.Second):
		t.Fatal("finish message did not reach Bailian")
	}
	waitForAudioState(t, func() bool {
		chunks, err := repository.ListAudioChunks(context.Background(), lecture.ID)
		return err == nil && len(chunks) == 2 && chunks[0].ASRStatus == "done" && chunks[1].ASRStatus == "done"
	})
	got, err := repository.ListTranscriptSegments(t.Context(), lecture.ID)
	if err != nil || len(got) != 1 || got[0].ID != final.SentenceID || got[0].ChunkID != first.ID ||
		got[0].RawText != "这是 eye again value 和特徵值。" || got[0].RepairedText != final.Text || got[0].EndMS != 1230 {
		t.Fatalf("cross-chunk final duplicated, clipped, or overwritten: %+v %v", got, err)
	}
	retry := uploadBailianRecording(t, api, lecture.ID, 0, 0, 1000, firstWAV)
	if retry.ID != first.ID || retry.ASRStatus != "done" {
		t.Fatalf("idempotent retry of original recording changed its identity: %+v", retry)
	}
}

func TestLiveBailianRevocationDiscardsUncommittedFinal(t *testing.T) {
	cloud := serveBailianFixture(t, 0)
	api, repository, lecture := isolatedRecording(t)
	setLiveBailianFixtureKey(t, api, "sk-fixture-bailian-asr-key")
	resumeFixtureRecording(t, api, lecture.ID)
	server := httptest.NewServer(api.Handler())
	t.Cleanup(server.Close)
	workerDone := startAudioTestWorker(t, api)
	t.Cleanup(workerDone)
	events, unsubscribe := api.deps.Hub.Subscribe()
	t.Cleanup(unsubscribe)
	socket, status := liveBailianSocket(t, server.URL, lecture.ID, false)
	if status["type"] != "ready" || status["hotwords"] != false || <-cloud.readyVocab != "" {
		t.Fatalf("opt-out still sent course hotwords: %v", status)
	}
	sendBailianPCM(t, socket, 13)
	_ = receiveBailianDraft(t, events, func(d liveASRDraft) bool { return d.Final })
	// The provider returned a final, but there is no durable audio yet. A
	// revoke-and-readd between display and SQLite must still expire that take.
	setLiveBailianFixtureKey(t, api, "")
	setLiveBailianFixtureKey(t, api, "sk-fixture-bailian-asr-key")
	select {
	case <-cloud.wsClosed:
	case <-time.After(3 * time.Second):
		t.Fatal("revocation did not close the upstream stream")
	}
	wav := importWAV(1230)
	chunk := uploadBailianRecording(t, api, lecture.ID, 0, 0, 1230, wav)
	waitForAudioState(t, func() bool {
		current, err := repository.GetAudioChunk(t.Context(), lecture.ID, chunk.ID)
		return err == nil && current.ASRStatus == "pending_offline"
	})
	if got, err := repository.ListTranscriptSegments(t.Context(), lecture.ID); err != nil || len(got) != 0 {
		t.Fatalf("revoked result reached durable transcripts: %+v %v", got, err)
	}
	if got, err := os.ReadFile(chunk.FilePath); err != nil || !bytes.Equal(got, wav) {
		t.Fatalf("original recording was not retained for retry: %v", err)
	}
}

func TestLiveBailianProviderExitPreservesPendingRecording(t *testing.T) {
	cloud := serveBailianFixture(t, 2)
	api, repository, lecture := isolatedRecording(t)
	setLiveBailianFixtureKey(t, api, "sk-fixture-bailian-asr-key")
	resumeFixtureRecording(t, api, lecture.ID)
	server := httptest.NewServer(api.Handler())
	t.Cleanup(server.Close)
	t.Cleanup(startAudioTestWorker(t, api))
	events, unsubscribe := api.deps.Hub.Subscribe()
	t.Cleanup(unsubscribe)
	socket, status := liveBailianSocket(t, server.URL, lecture.ID, false)
	if status["type"] != "ready" || <-cloud.readyVocab != "" {
		t.Fatalf("could not start a stream without hotwords: %v", status)
	}
	sendBailianPCM(t, socket, 1)
	partial := receiveBailianDraft(t, events, func(d liveASRDraft) bool { return !d.Final && !d.Cleared })
	wav := importWAV(1000)
	chunk := uploadBailianRecording(t, api, lecture.ID, 0, 0, 1000, wav)
	if chunk.ASRStatus != "saved" {
		t.Fatalf("audio was not durably queued while the stream had a partial: %+v", chunk)
	}
	sendBailianPCM(t, socket, 1)
	cleared := receiveBailianDraft(t, events, func(d liveASRDraft) bool { return d.Cleared })
	if cleared.SentenceID != partial.SentenceID {
		t.Fatalf("provider exit did not clear the same partial: %+v", cleared)
	}
	waitForAudioState(t, func() bool {
		current, err := repository.GetAudioChunk(t.Context(), lecture.ID, chunk.ID)
		return err == nil && current.ASRStatus == "pending_offline"
	})
	if got, err := repository.ListTranscriptSegments(t.Context(), lecture.ID); err != nil || len(got) != 0 {
		t.Fatalf("partial was persisted as a sentence: %+v %v", got, err)
	}
	if got, err := os.ReadFile(chunk.FilePath); err != nil || !bytes.Equal(got, wav) {
		t.Fatalf("provider exit changed the queued original: %v", err)
	}
}

func TestCapturePauseDisconnectsProviderAndResumeUsesFreshSocket(t *testing.T) {
	cloud := serveBailianFixture(t, 0)
	api, r, l := isolatedRecording(t)
	setLiveBailianFixtureKey(t, api, "sk-fixture-bailian-asr-key")
	srv := httptest.NewServer(api.Handler())
	defer srv.Close()
	resumeFixtureRecording(t, api, l.ID)
	ws, state := liveBailianSocket(t, srv.URL, l.ID, false)
	if state["type"] != "ready" {
		t.Fatal(state)
	}
	events, unsub := api.deps.Hub.Subscribe()
	defer unsub()
	sendBailianPCM(t, ws, 1)
	_ = receiveBailianDraft(t, events, func(d liveASRDraft) bool { return !d.Final })
	captureCommand(t, api, l.ID, "pause", "", 200)
	select {
	case <-cloud.wsClosed:
	case <-time.After(time.Second * 3):
		t.Fatal("upstream stayed open")
	}
	before, _ := r.GetUsageSummary(t.Context(), "")
	closed, res := liveBailianSocket(t, srv.URL, l.ID, false)
	_ = closed.Close()
	if res["type"] != "error" {
		t.Fatal("paused stream accepted", res)
	}
	after, _ := r.GetUsageSummary(t.Context(), "")
	if before.AllTime.AudioSeconds != after.AllTime.AudioSeconds {
		t.Fatal("billed during pause")
	}
	captureCommand(t, api, l.ID, "resume", "", 200)
	fresh, res := liveBailianSocket(t, srv.URL, l.ID, false)
	if res["type"] != "ready" {
		t.Fatal(res)
	}
	_ = fresh.Close()
}

func TestLiveAuthFailureWaitsForCredentialChange(t *testing.T) {
	api, _, lec := isolatedRecording(t)
	var mu sync.Mutex
	calls := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		w.WriteHeader(401)
	}))
	defer provider.Close()
	t.Setenv("BAILIAN_ASR_WS_URL", "ws"+strings.TrimPrefix(provider.URL, "http")+"/api-ws/v1/inference")
	t.Setenv("BAILIAN_ASR_API_BASE_URL", provider.URL)
	srv := httptest.NewServer(api.Handler())
	defer srv.Close()
	resumeFixtureRecording(t, api, lec.ID)
	for _, k := range []string{"sk-fixture-wrong", "sk-fixture-changed"} {
		setLiveBailianFixtureKey(t, api, k)
		for range 2 {
			ws, msg := liveBailianSocket(t, srv.URL, lec.ID, false)
			_ = ws.Close()
			if msg["type"] != "error" || msg["retryable"] != false {
				t.Fatal(msg)
			}
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 2 {
		t.Fatal(calls)
	}
	if api.localASRStatus().Ready {
		t.Fatal("no local model")
	}
}

func TestModelSelectionRequiresCompatibleLanguageAndInstalledPackage(t *testing.T) {
	api, _, _ := isolatedRecording(t)
	if (asrPreference{Language: "zh", Model: "whisper-small.en-int8"}).valid() {
		t.Fatal("accepted English-only")
	}
	if err := api.saveASRPreference(t.TempDir()+"/asr.json", asrPreference{Language: "auto", Model: "whisper-large-v3-turbo-int8"}); err != nil {
		t.Fatal(err)
	}
	if st := api.localASRStatus(); st.languageHint != "auto" || st.Ready || st.VAD {
		t.Fatal(st)
	}
	api.RetryOfflineAudio()
	if len(api.audioRecover) > 0 {
		t.Fatal("woke parked queue without model")
	}
}
