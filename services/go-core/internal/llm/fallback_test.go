package llm

import (
	"context"
	"encoding/json"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSafeFallback(t *testing.T) {
	segments := []repo.TranscriptSegment{{StartMS: 1, EndMS: 23, RawText: "local evidence"}}
	for status, reason := range map[int]string{401: "invalid_api_key", 402: "insufficient_balance", 429: "rate_limited", 200: "invalid_response"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			w.Write([]byte(`{"choices":[{"message":{"content":"private data"}}],"message":"private data"}`))
		}))
		c := NewDeepSeekClient(srv.URL, nil)
		out := c.Catchup(context.Background(), "key", "c", "l", 2, segments)
		srv.Close()
		body, _ := json.Marshal(out)
		if !out.Degraded || out.DegradedReason != reason || len(out.KeyPoints) != 1 || strings.Contains(string(body), "private data") {
			t.Errorf("%d: %s", status, body)
		}
		if manual := c.BuildOutlineAndRadar(context.Background(), "key", "c", "l", segments, false); manual.DegradedReason != "local_only" || manual.Degraded {
			t.Errorf("explicit local: %+v", manual)
		}
	}
	if Failed(context.DeadlineExceeded).DegradedReason != "timeout" {
		t.Fatal("timeout")
	}
}
