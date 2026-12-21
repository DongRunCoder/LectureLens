package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestStreamEventContracts(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "stream.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Stream bool }
		json.NewDecoder(r.Body).Decode(&in)
		if !in.Stream {
			t.Error("not streaming")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: "+`{"choices":[{"delta":{"reasoning_content":"思考"}}]}`+"\n\ndata: "+`{"choices":[{"delta":{"content":"{\"summary_zh\":\"你好\"}"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()
	srv := New(Dependencies{Store: store, DataDir: dir, Token: "test-secret-session-token-123456", DeepSeek: llm.NewDeepSeekClient(upstream.URL, nil)})
	ctx := t.Context()
	c, _ := srv.deps.Repo.CreateCourse(ctx, "MATH", "Math", "Fall")
	l, _ := srv.deps.Repo.CreateLecture(ctx, c.ID, "Algebra", "live")
	_, err = srv.deps.Repo.InsertTranscriptSegments(ctx, l.ID, []repo.TranscriptSegment{{StartMS: 0, EndMS: 1200, RawText: "Vectors are important."}})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := srv.deps.Tutor.CreateSession(ctx, c.ID, "", "Vectors", "socratic")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, body string }{
		{"courses/" + c.ID + "/qa", `{"question":"vectors"}`},
		{"tutor/sessions/" + sess.ID + "/messages", `{"message":"How do I start?"}`},
		{"lectures/" + l.ID + "/catchup", "{}"},
	} {
		isCatchup := strings.HasSuffix(tc.path, "catchup")
		if isCatchup {
			syncTestSecrets(t, srv.Handler(), `{"deepseek":"fixture"}`)
		}
		r := httptest.NewRequest("POST", "/api/v1/"+tc.path+"/stream", strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer test-secret-session-token-123456")
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		body := w.Body.String()
		if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "text/event-stream") || !strings.Contains(body, "context_budget") {
			t.Fatalf("%s %d %s", tc.path, w.Code, body)
		}
		if isCatchup && (!strings.Contains(body, "event: reasoning_delta") || !strings.Contains(body, "你好")) {
			t.Fatal(body)
		}
		last := -1
		for _, ev := range []string{"meta", "content_delta", "citations", "verification", "done"} {
			i := strings.Index(body, "event: "+ev)
			if i <= last {
				t.Fatalf("%s %s", tc.path, body)
			}
			last = i
		}
	}
}
