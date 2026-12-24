package asr

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestBatchASRCircuitSkipsFailuresAndRetriesNewKey(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer up.Close()
	router := NewHybridRouter(up.URL, nil, nil)
	file := filepath.Join(t.TempDir(), "audio.wav")
	if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	req := TranscribeRequest{AudioPath: file, CloudAPIKey: "first"}
	for range 3 {
		res := router.TranscribeChunk(t.Context(), req)
		if res.Mode != "offline_queued" || !res.Retryable {
			t.Fatal(res)
		}
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("sent %d requests", n)
	}
	req.CloudAPIKey = "new"
	router.TranscribeChunk(t.Context(), req)
	if calls.Load() != 3 {
		t.Fatal("credential update did not allow retry")
	}
}

func TestASRAuthStopsAfterOneFailure(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("language") != "zh" {
			t.Error(r.URL.RawQuery)
		}
		w.WriteHeader(401)
	}))
	defer up.Close()
	h := NewHybridRouter(up.URL, nil, nil)
	file := filepath.Join(t.TempDir(), "voice.wav")
	if err := os.WriteFile(file, []byte("fake"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"a", "a", "a", "b"} {
		if h.TranscribeChunk(t.Context(), TranscribeRequest{CloudAPIKey: key, AudioPath: file, Language: "zh"}).Retryable {
			t.Fatal("retry authentication failure")
		}
	}
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}
