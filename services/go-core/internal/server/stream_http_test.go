package server

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestSSEHTTPReadsBodyFlushesAndCancels(t *testing.T) {
	api, r, l := isolatedRecording(t)
	_, err := r.InsertTranscriptSegments(t.Context(), l.ID, []repo.TranscriptSegment{{StartMS: 0, EndMS: 500, RawText: "Hello class"}})
	if err != nil {
		t.Fatal(err)
	}
	canceled := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: "+`{"choices":[{"delta":{"reasoning_content":"first"}}]}`+"\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			close(canceled)
		case <-time.After(4 * time.Second):
		}
	}))
	defer up.Close()
	srv := New(Dependencies{Repo: r, Store: api.deps.Store, DataDir: api.deps.DataDir, Token: "test-secret-session-token-123456", DeepSeek: llm.NewDeepSeekClient(up.URL, nil)})
	syncTestSecrets(t, srv.Handler(), `{"deepseek":"fixture"}`)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", ts.URL+"/api/v1/courses/"+l.CourseID+"/qa/stream", strings.NewReader(`{"question":"Hello class"}`))
	req.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	scanner := bufio.NewScanner(res.Body)
	for scanner.Scan() {
		if scanner.Text() == "event: error" {
			t.Fatal("valid POST body lost")
		}
		if scanner.Text() == "event: reasoning_delta" {
			cancel()
			select {
			case <-canceled:
				return
			case <-time.After(time.Second):
				t.Fatal("SSE disconnect did not stop upstream")
			}
		}
	}
	t.Fatalf("no incremental frame: %v", scanner.Err())
}
