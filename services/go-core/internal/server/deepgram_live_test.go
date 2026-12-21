package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/gorilla/websocket"
)

func TestDeepgramLiveHandshakeFinalAndRevoke(t *testing.T) {
	api, r, lecture := isolatedRecording(t)
	_, err := r.UpsertGlossaryTermWithHint(t.Context(), lecture.CourseID, "Eigenvalue", "特征值", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(stopped)
		q := r.URL.Query()
		if r.Header.Get("Authorization") != "Token fixture-asr" || q.Get("model") != "nova-3" || q.Get("keyterm") != "Eigenvalue" || q.Get("endpointing") != "500" || q.Get("encoding") != "linear16" || q.Get("sample_rate") != "16000" || q.Get("interim_results") != "true" {
			t.Error("bad Nova-3 handshake")
		}
		up := websocket.Upgrader{}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		for i := 0; i < 2; i++ {
			if kind, _, err := ws.ReadMessage(); err != nil || kind != websocket.BinaryMessage {
				return
			}
			msg := map[string]any{"type": "Results", "start": 0, "duration": 0.1, "is_final": i == 1, "speech_final": i == 1, "channel": map[string]any{"alternatives": []any{map[string]string{"transcript": "Eigenvalue"}}}}
			if err := ws.WriteJSON(msg); err != nil {
				return
			}
		}
		ws.ReadMessage()
	}))
	defer upstream.Close()
	t.Setenv("DEEPGRAM_LIVE_WS_URL", "ws"+strings.TrimPrefix(upstream.URL, "http")+"/v1/listen")
	api.deps.Vault.Set(secrets.ProviderCloudASR, "fixture-asr")
	resumeFixtureRecording(t, api, lecture.ID)
	srv := httptest.NewServer(api.Handler())
	defer srv.Close()
	events, stop := api.deps.Hub.Subscribe()
	defer stop()
	d := websocket.Dialer{Subprotocols: []string{liveASRProtocol, "fixture"}}
	ws, _, err := d.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/v1/lectures/"+lecture.ID+"/live/asr", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	ws.WriteJSON(map[string]any{"provider": "deepgram", "hotwords": true, "translate": false})
	var status map[string]any
	if err := ws.ReadJSON(&status); err != nil || status["type"] != "ready" || status["provider"] != "deepgram" {
		t.Fatalf("not ready: %v %v", status, err)
	}
	sendBailianPCM(t, ws, 2)
	draft := receiveBailianDraft(t, events, func(d liveASRDraft) bool { return !d.Final })
	final := receiveBailianDraft(t, events, func(d liveASRDraft) bool { return d.Final })
	if final.SentenceID != draft.SentenceID || final.EndMS != 100 {
		t.Fatal(final)
	}
	api.deps.Vault.Set(secrets.ProviderCloudASR, "")
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("revoked stream still open")
	}
}
