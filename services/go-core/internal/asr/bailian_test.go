package asr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestBailianDuplexTaskAndDrain(t *testing.T) {
	type control struct {
		Header struct {
			TaskID    string `json:"task_id"`
			Action    string `json:"action"`
			Streaming string `json:"streaming"`
		} `json:"header"`
		Payload struct {
			Model      string         `json:"model"`
			Parameters map[string]any `json:"parameters"`
			Input      map[string]any `json:"input"`
		} `json:"payload"`
	}
	audio := bytes.Repeat([]byte{0x01, 0xff}, 1600)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api-ws/v1/inference" || r.Header.Get("Authorization") != "Bearer test-bailian-key" {
			t.Error("incorrect Bailian handshake")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		upgrade := websocket.Upgrader{}
		conn, err := upgrade.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		var start control
		if err := conn.ReadJSON(&start); err != nil {
			t.Errorf("read run-task: %v", err)
			return
		}
		params := start.Payload.Parameters
		if start.Header.Action != "run-task" || start.Header.Streaming != "duplex" || start.Header.TaskID == "" ||
			start.Payload.Model != bailianModel || params["sample_rate"] != float64(16000) || params["format"] != "pcm" ||
			params["max_sentence_silence"] != float64(650) || params["vocabulary_id"] != "vocab-fixture-001" || params["language_hints"] != nil ||
			start.Payload.Input["context"] == nil {
			t.Errorf("incorrect stream options: %#v", params)
		}
		event := func(name string, sentence map[string]any) error {
			return conn.WriteJSON(map[string]any{
				"header":  map[string]any{"task_id": start.Header.TaskID, "event": name},
				"payload": map[string]any{"output": map[string]any{"sentence": sentence}},
			})
		}
		if err := event("task-started", nil); err != nil {
			t.Errorf("write task-started: %v", err)
			return
		}
		kind, received, err := conn.ReadMessage()
		if err != nil || kind != websocket.BinaryMessage || !bytes.Equal(audio, received) {
			t.Errorf("incorrect PCM: type=%d bytes=%d err=%v", kind, len(received), err)
			return
		}
		if err := event("result-generated", map[string]any{"sentence_id": 0, "heartbeat": true}); err != nil {
			t.Errorf("write heartbeat: %v", err)
			return
		}
		if err := event("result-generated", map[string]any{"sentence_id": 1, "begin_time": 20, "end_time": nil, "text": "这是 eigen"}); err != nil {
			t.Errorf("write partial: %v", err)
			return
		}
		var finish control
		if err := conn.ReadJSON(&finish); err != nil || finish.Header.Action != "finish-task" || finish.Header.TaskID != start.Header.TaskID || finish.Payload.Input == nil {
			t.Errorf("incorrect finish-task: %+v, %v", finish, err)
			return
		}
		if err := event("result-generated", map[string]any{
			"sentence_id": 1, "begin_time": 20, "end_time": 96, "text": "这是 eigenvalue。", "sentence_end": true,
			"words": []map[string]any{{"begin_time": 50, "end_time": 96, "text": "eigenvalue", "punctuation": "。"}},
		}); err != nil {
			t.Errorf("write final result: %v", err)
			return
		}
		if err := event("task-finished", nil); err != nil {
			t.Errorf("write task-finished: %v", err)
		}
	}))
	defer provider.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	client := NewBailianClient("ws"+strings.TrimPrefix(provider.URL, "http")+"/api-ws/v1/inference", "")
	session, err := client.Open(ctx, BailianConfig{
		APIKey: "test-bailian-key", VocabularyID: "vocab-fixture-001", Context: "线性代数 Eigenvalue", SentenceSilenceMS: 650,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.SendPCM([]byte{1, 2, 3}); err == nil {
		t.Fatal("accepted odd-length PCM")
	}
	if err := session.SendPCM(audio); err != nil {
		t.Fatal(err)
	}
	partial, err := session.Next()
	if err != nil || partial.ID != 1 || partial.Final || partial.Text != "这是 eigen" {
		t.Fatalf("partial: %+v %v", partial, err)
	}
	if err := session.Finish(); err != nil {
		t.Fatal(err)
	}
	if err := session.SendPCM(audio); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("PCM after Finish: %v", err)
	}
	final, err := session.Next()
	if err != nil || !final.Final || final.ID != 1 || final.BeginMS != 20 || final.EndMS != 96 || final.Text != "这是 eigenvalue。" || len(final.Words) != 1 || final.Words[0].Text != "eigenvalue" {
		t.Fatalf("final: %+v %v", final, err)
	}
	if _, err := session.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("drain: %v", err)
	}
}

func TestBailianVocabularyReusesAndUpdatesCourse(t *testing.T) {
	var id string
	var stored []BailianHotword
	var creates int
	var updates int
	var pendingQuery bool
	var pendingQueries int
	store, err := db.Open(filepath.Join(t.TempDir(), "vocab.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	meter := Meter{Repo: repo.New(store), CourseID: "vocab"}
	requests := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/api/v1/services/audio/asr/customization" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("incorrect vocabulary route/authentication")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req struct {
			Model string `json:"model"`
			Input struct {
				Action string           `json:"action"`
				ID     string           `json:"vocabulary_id"`
				Model  string           `json:"target_model"`
				Prefix string           `json:"prefix"`
				Words  []BailianHotword `json:"vocabulary"`
			} `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "speech-biasing" {
			t.Errorf("incorrect vocabulary body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		output := map[string]any{}
		switch req.Input.Action {
		case "list_vocabulary":
			if len(req.Input.Prefix) > 10 || len(req.Input.Prefix) == 0 {
				t.Error("invalid vocabulary prefix")
			}
			if strings.HasPrefix(id, "vocab-"+req.Input.Prefix+"-") {
				output["vocabulary_list"] = []map[string]string{{"vocabulary_id": id, "status": "OK"}}
			}
		case "create_vocabulary":
			if req.Input.Model != bailianModel {
				t.Error("vocabulary targeted a different model")
			}
			creates++
			stored = req.Input.Words
			pendingQuery = true
			id = "vocab-" + req.Input.Prefix + "-fixture"
			output["vocabulary_id"] = id
		case "query_vocabulary":
			output = map[string]any{"target_model": bailianModel, "vocabulary": stored, "status": "OK"}
			if pendingQuery {
				output["status"] = "UNDEPLOYED"
				pendingQuery = false
				pendingQueries++
			}
		case "update_vocabulary":
			updates++
			stored = req.Input.Words
			pendingQuery = true
		default:
			t.Errorf("unexpected vocabulary action: %s", req.Input.Action)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"output": output})
	}))
	defer api.Close()
	first := []BailianHotword{{Text: "  eigenvalue  ", Lang: "en"}, {Text: "特征向量", Lang: "zh", Weight: 5}}
	client := NewBailianClient("", api.URL)
	client.Meter = meter
	created, err := client.Vocabulary(t.Context(), "fixture", "stable-course-uuid", first)
	if err != nil || created == "" {
		t.Fatalf("create: %q %v", created, err)
	}
	// A fresh client represents Core restarting with the original course ID.
	client = NewBailianClient("", api.URL+"/api/v1")
	client.Meter = meter
	reused, err := client.Vocabulary(t.Context(), "fixture", "stable-course-uuid", []BailianHotword{first[1], first[0]})
	if err != nil || reused != created {
		t.Fatalf("reuse: %q %v", reused, err)
	}
	changed := []BailianHotword{{Text: "orthogonal projection", Lang: "en", Weight: 4}}
	updated, err := client.Vocabulary(t.Context(), "fixture", "stable-course-uuid", changed)
	if err != nil || updated != created {
		t.Fatalf("update: %q %v", updated, err)
	}
	api.Close()
	summary, err := meter.Repo.GetUsageSummary(t.Context(), "vocab")
	if err != nil || summary.AllTime.Requests != int64(requests) || summary.AllTime.AudioSeconds != 0 {
		t.Fatal(summary, requests, err)
	}
	if creates != 1 || updates != 1 || pendingQueries != 2 || !slices.Equal(stored, changed) {
		t.Fatalf("unexpected vocabulary state: creates=%d updates=%d pending=%d stored=%v", creates, updates, pendingQueries, stored)
	}
}

func TestBailianDefaultWorkspaceUsesRegionalPublicEndpoints(t *testing.T) {
	for _, tc := range []struct{ region, host string }{
		{"", "dashscope.aliyuncs.com"},
		{"cn-beijing", "dashscope.aliyuncs.com"},
		{"ap-southeast-1", "dashscope-intl.aliyuncs.com"},
	} {
		ws, api, err := BailianWorkspaceURLs("default", tc.region)
		if err != nil || ws != "wss://"+tc.host+"/api-ws/v1/inference" || api != "https://"+tc.host+"/api/v1" {
			t.Fatalf("default workspace region %q: %s %s %v", tc.region, ws, api, err)
		}
	}
}

func TestBailianEndpointAndErrorSanitization(t *testing.T) {
	ws, api, err := BailianWorkspaceURLs("ll-fixture", "ap-southeast-1")
	if err != nil || ws != "wss://ll-fixture.ap-southeast-1.maas.aliyuncs.com/api-ws/v1/inference" ||
		api != "https://ll-fixture.ap-southeast-1.maas.aliyuncs.com/api/v1" {
		t.Fatalf("workspace: %s %s %v", ws, api, err)
	}
	if _, _, err := BailianWorkspaceURLs("ll-fixture.other-domain.test", ""); err == nil || validBailianEndpoint("ws://remoteserver.test", "wss", "ws") {
		t.Fatal("accepted unsafe workspace syntax or plaintext upstream")
	}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, r.Header.Get("Authorization"), http.StatusForbidden)
	}))
	defer provider.Close()
	key := "secret-value-fixture"
	client := NewBailianClient("ws"+strings.TrimPrefix(provider.URL, "http"), provider.URL)
	_, err = client.Open(t.Context(), BailianConfig{APIKey: key})
	if err == nil || !strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), key) {
		t.Fatalf("unsafe or missing WS error: %v", err)
	}
	_, err = client.Vocabulary(t.Context(), key, "course", []BailianHotword{{Text: "fixture"}})
	if err == nil || !strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), key) {
		t.Fatalf("unsafe or missing vocabulary error: %v", err)
	}
}

func TestBailianCancelUnblocksReader(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrade := websocket.Upgrader{}
		socket, err := upgrade.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer socket.Close()
		var start struct {
			Header struct {
				TaskID string `json:"task_id"`
			} `json:"header"`
		}
		if err := socket.ReadJSON(&start); err != nil {
			return
		}
		if err := socket.WriteJSON(map[string]any{
			"header": map[string]string{"event": "task-started", "task_id": start.Header.TaskID},
		}); err != nil {
			return
		}
		_, _, _ = socket.ReadMessage()
	}))
	defer provider.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := NewBailianClient("ws"+strings.TrimPrefix(provider.URL, "http"), "")
	session, err := client.Open(ctx, BailianConfig{APIKey: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result := make(chan error, 1)
	go func() {
		_, err := session.Next()
		result <- err
	}()
	cancel()
	select {
	case err := <-result:
		if err == nil || errors.Is(err, io.EOF) {
			t.Fatalf("cancelled stream treated as finished: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled stream read was left blocked")
	}
}

func TestTaskFailureKeepsASRStatus(t *testing.T) {
	for code, status := range map[string]int{"InvalidApiKey": 401, "Forbidden": 403, "Throttling": 429, "other": 502} {
		var ev bailianEvent
		ev.Header.Code = code
		if ev.failure().(*OpenError).Status != status {
			t.Fatal(code)
		}
	}
}
