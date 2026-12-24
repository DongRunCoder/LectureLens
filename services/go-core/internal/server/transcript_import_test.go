package server

import (
	"bytes"
	"encoding/json"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestImportScopeRetryAndAtomicReplace(t *testing.T) {
	api, r, l := isolatedRecording(t)
	ctx := t.Context()
	native, err := r.InsertTranscriptSegments(ctx, l.ID, []repo.TranscriptSegment{{RawText: "native", StartMS: 0, EndMS: 900}})
	if err != nil {
		t.Fatal(err)
	}
	send := func(text, request, mode, replace string, want int) map[string]any {
		buf, _ := json.Marshal(map[string]any{"content": "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\n" + text + "\n", "request_id": request, "mode": mode, "replace_import_id": replace, "translate": true})
		req := httptest.NewRequest("POST", "/api/v1/lectures/"+l.ID+"/import-transcript", bytes.NewReader(buf))
		req.Header.Set("Authorization", "Bearer fixture")
		req.Header.Set("Prefer", "respond-async")
		w := httptest.NewRecorder()
		api.Handler().ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	out := send("first", "k", "append", "", 202)
	id := out["import_id"].(string)
	job := out["job_id"].(string)
	if send("first", "k", "append", "", 202)["job_id"] != job || send("first", "k2", "append", "", 202)["import_id"] != id {
		t.Fatal("duplicate")
	}
	send("other", "k", "append", "", 409)
	send("replacement", "new", "replace", native[0].ID, 409)
	send(strings.Repeat("a", 4100), "new", "replace", id, 400)
	if segs, _ := r.ListTranscriptSegments(ctx, l.ID); len(segs) != 2 || segs[1].RawText != "first" {
		t.Fatal(segs)
	}
	send("replacement", "new", "replace", id, 202)
	if j, e := r.GetJob(ctx, job); e != nil || j.State != "cancelled" {
		t.Fatal(j, e)
	}
	if segs, _ := r.ListTranscriptSegments(ctx, l.ID); len(segs) != 2 || segs[0].ID != native[0].ID || segs[1].RawText != "replacement" {
		t.Fatal(segs)
	}
}

func TestImportRacesAndCancelledTranslation(t *testing.T) {
	api, r, l := isolatedRecording(t)
	ctx := t.Context()
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(started)
		_, err := r.ImportSubtitles(ctx, l.ID, "r", "append", "", true, []repo.TranscriptSegment{{RawText: "import", EndMS: 950}})
		done <- err
	}()
	<-started
	captureCommand(t, api, l.ID, "start", "", 200)
	if err := <-done; err != nil && err != repo.ErrRecordingActive {
		t.Fatal(err)
	}
	if current, e := r.GetLecture(ctx, l.ID); e != nil || current.Status != "recording" {
		t.Fatal(current, e)
	}
	captureCommand(t, api, l.ID, "stop", "", 200)
	out, err := r.ImportSubtitles(ctx, l.ID, "r", "append", "", true, []repo.TranscriptSegment{{RawText: "import", EndMS: 950}})
	if err != nil {
		t.Fatal(err)
	}
	j, err := r.ClaimJob(ctx, out.JobID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.ControlJob(ctx, j.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	if _, err = r.CommitSubtitleBatch(ctx, j, out.Segments, map[string]string{out.Segments[0].ID: "cancelled"}, func(f func() error) error { return f() }); err != repo.ErrJobConflict {
		t.Fatal(err)
	}
	if segs, e := r.ListTranscriptSegments(ctx, l.ID); e != nil || len(segs) != 1 || segs[0].ZhTranslation != "" {
		t.Fatal(segs, e)
	}
}
