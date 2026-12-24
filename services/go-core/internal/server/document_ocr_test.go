package server

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func ocrAction(api *Server, id, action, body string) *httptest.ResponseRecorder {
	method := "POST"
	if body == "get" {
		method = "GET"
		body = ""
	}
	req := httptest.NewRequest(method, "/api/v1/documents/"+id+"/"+action, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer tok-scan")
	res := httptest.NewRecorder()
	api.Handler().ServeHTTP(res, req)
	return res
}

type scanProbe struct {
	calls, cloud, active, peak atomic.Int32
	delay                      time.Duration
	fail                       atomic.Bool
}

func (w *scanProbe) PostJSONWithHeaders(ctx context.Context, path string, in any, h map[string]string, out any) error {
	w.calls.Add(1)
	if h["X-Vision-Api-Key"] != "" {
		w.cloud.Add(1)
	}
	n := w.active.Add(1)
	defer w.active.Add(-1)
	for old := w.peak.Load(); old < n && !w.peak.CompareAndSwap(old, n); old = w.peak.Load() {
	}
	if w.fail.Load() {
		return fmt.Errorf("interrupted")
	}
	number := in.(map[string]any)["page_numbers"].([]int)[0]
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(w.delay):
	}
	return json.Unmarshal([]byte(fmt.Sprintf(`{"pages":[{"page_no":%d,"vision_status":"vision_api","enhanced_markdown":"transcription %d"}],"attempts_usage":[{"status":"ok","http_status":200,"prompt_tokens":300}]}`, number, number)), out)
}
func scanFixture(t *testing.T, count int) (*Server, string, *scanProbe) {
	dir := t.TempDir()
	st, e := db.Open(filepath.Join(dir, "d.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { st.Close() })
	v := secrets.NewVault()
	v.Set(secrets.ProviderVision, "fixture")
	w := &scanProbe{delay: 30 * time.Millisecond}
	api := New(Dependencies{Store: st, Vault: v, DataDir: dir, Token: "tok-scan", DocWorker: w})
	c, _ := api.deps.Repo.CreateCourse(t.Context(), "C", "test", "")
	doc := repo.Document{CourseID: c.ID, DocType: "slides", Title: "sample", SHA256: strings.Repeat("a", 64)}
	pages := make([]repo.DocumentPage, count)
	for i := range pages {
		pages[i] = repo.DocumentPage{PageNo: i + 1, NeedsVision: true}
	}
	doc, _, e = api.persistDocumentUpload(t.Context(), doc, pages, "", ".pdf", []byte("test"))
	if e != nil {
		t.Fatal(e)
	}
	return api, doc.ID, w
}
func scanStatus(t *testing.T, api *Server, id string) (repo.Job, string) {
	res := ocrAction(api, id, "process", "get")
	var v struct {
		Job   repo.Job `json:"job"`
		Quote string   `json:"quote_id"`
	}
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &v) != nil {
		t.Fatal(res.Code, res.Body)
	}
	return v.Job, v.Quote
}
func waitScan(t *testing.T, api *Server, id, state string) repo.Job {
	deadline := time.Now().Add(time.Second * 10)
	for {
		job, _ := scanStatus(t, api, id)
		if job.State == state {
			return job
		}
		if time.Now().After(deadline) {
			t.Fatal(state, job)
		}
		time.Sleep(15 * time.Millisecond)
	}
}
func TestOCRThresholdSelectionAndLocal(t *testing.T) {
	for _, count := range []int{25, 26, 120} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			api, id, w := scanFixture(t, count)
			stop := runOCRWorkerForTest(t, api)
			defer stop()
			if count == 25 {
				waitScan(t, api, id, "done")
				if w.cloud.Load() != 25 || w.peak.Load() != 4 {
					t.Fatal(w.cloud.Load(), w.peak.Load())
				}
				return
			}
			waitScan(t, api, id, "awaiting_confirmation")
			_, q := scanStatus(t, api, id)
			if w.calls.Load() != 0 || q == "" {
				t.Fatal("ran before approval")
			}
			model := "qwen-vl-max"
			api.deps.Vault.Apply(secrets.Patch{DashScopeOCRModel: &model})
			if rec := ocrAction(api, id, "confirm-ocr", `{"mode":"all","quote_id":"`+q+`"}`); rec.Code != 409 {
				t.Fatal(rec.Code, rec.Body)
			}
			_, next := scanStatus(t, api, id)
			if q == next || w.calls.Load() != 0 {
				t.Fatal("stale approval")
			}
			sel := `"selected","page_numbers":[2,4]`
			if count == 120 {
				sel = `"local"`
			}
			if rec := ocrAction(api, id, "confirm-ocr", `{"quote_id":"`+next+`","mode":`+sel+`}`); rec.Code != 202 {
				t.Fatal(rec.Code, rec.Body)
			}
			waitScan(t, api, id, "done")
			if count == 120 && (w.calls.Load() != 120 || w.cloud.Load() != 0) || count == 26 && (w.calls.Load() != 2 || w.cloud.Load() != 2) {
				t.Fatal(w.calls.Load(), w.cloud.Load())
			}
		})
	}
}
func TestOCRRescanFailureKeepsPriorAndPauseCancels(t *testing.T) {
	api, id, w := scanFixture(t, 2)
	stop := runOCRWorkerForTest(t, api)
	defer stop()
	waitScan(t, api, id, "done")
	w.fail.Store(true)
	if r := ocrAction(api, id, "pages/1/rescan", ""); r.Code != 202 {
		t.Fatal(r.Code, r.Body)
	}
	deadline := time.Now().Add(4 * time.Second)
	for w.calls.Load() < 3 {
		time.Sleep(time.Millisecond * 10)
		if time.Now().After(deadline) {
			t.Fatal("rescan never ran")
		}
	}
	if r := ocrAction(api, id, "pause", ""); r.Code >= 300 {
		t.Fatal(r.Code, r.Body)
	}
	if r := ocrAction(api, id, "cancel", ""); r.Code >= 300 {
		t.Fatal(r.Code, r.Body)
	}
	pages, err := api.deps.Repo.ListDocumentPages(t.Context(), id)
	if err != nil || pages[0].EnhancedMarkdown != "transcription 1" {
		t.Fatal(pages, err)
	}
}

func TestOCRParallelThroughput(t *testing.T) {
	if testing.Short() {
		t.Skip("timed simulated worker")
	}
	run := func(limit string) time.Duration {
		t.Setenv("LECTURE_LENS_OCR_CONCURRENCY", limit)
		api, id, w := scanFixture(t, 16)
		w.delay = 150 * time.Millisecond
		start := time.Now()
		stop := runOCRWorkerForTest(t, api)
		defer stop()
		waitScan(t, api, id, "done")
		if w.calls.Load() != 16 {
			t.Fatalf("expected one call per page: %d", w.calls.Load())
		}
		return time.Since(start)
	}
	serial, parallel := run("1"), run("4")
	t.Logf("serial=%s parallel=%s ratio=%.2f", serial, parallel, float64(serial)/float64(parallel))
	if parallel >= serial/2 {
		t.Error("parallel scheduling lost its benefit")
	}
}
func TestOCRPauseResumeKeepsLatestGeneration(t *testing.T) {
	api, id, w := scanFixture(t, 6)
	w.delay = 200 * time.Millisecond
	stop := runOCRWorkerForTest(t, api)
	defer stop()
	deadline := time.Now().Add(3 * time.Second)
	for w.active.Load() < 4 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if r := ocrAction(api, id, "pause", ""); r.Code != 202 {
		t.Fatal(r.Code, r.Body)
	}
	time.Sleep(260 * time.Millisecond)
	job, _ := scanStatus(t, api, id)
	if job.State != "paused" || job.ProgressCurrent != 0 || w.calls.Load() != 4 {
		t.Fatal(job, w.calls.Load())
	}
	if r := ocrAction(api, id, "process", ""); r.Code != 202 {
		t.Fatal(r.Code, r.Body)
	}
	waitScan(t, api, id, "done")
	if w.calls.Load() != 10 {
		t.Fatal(w.calls.Load())
	}
	if r := ocrAction(api, id, "pages/3/rescan", ""); r.Code != 202 {
		t.Fatal(r.Code, r.Body)
	}
	waitScan(t, api, id, "done")
	if w.calls.Load() != 11 {
		t.Fatal(w.calls.Load())
	}
}
