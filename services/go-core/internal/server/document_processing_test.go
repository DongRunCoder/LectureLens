package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/dongruncoder/lecture-lens/go-core/internal/worker"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

type resumeOCRWorker struct {
	mu      sync.Mutex
	calls   map[int]int
	total   int
	blockAt int
	blocked chan struct{}
}

func (w *resumeOCRWorker) PostJSONWithHeaders(ctx context.Context, path string, payload any, headers map[string]string, out any) error {
	var request struct {
		PageNumbers []int `json:"page_numbers"`
		TextOnly    bool  `json:"text_only"`
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		return err
	}
	if path != "/v1/documents/parse" || request.TextOnly || len(request.PageNumbers) == 0 {
		return fmt.Errorf("unexpected parsing call for a legacy document with all base pages")
	}
	if headers["X-Vision-Api-Key"] == "" {
		return fmt.Errorf("missing test OCR route")
	}
	pages := make([]repo.DocumentPage, 0, len(request.PageNumbers))
	for _, number := range request.PageNumbers {
		w.mu.Lock()
		w.calls[number]++
		w.mu.Unlock()
		if number == w.blockAt {
			select {
			case <-w.blocked:
			default:
				close(w.blocked)
			}
			<-ctx.Done()
			return ctx.Err()
		}
		pages = append(pages, repo.DocumentPage{
			PageNo: number, NeedsVision: true, VisionStatus: "vision_api",
			EnhancedMarkdown: fmt.Sprintf("Recognized scan page %d with opening the quasar spectrograph.", number),
			Keywords:         []string{"quasar"},
		})
	}
	result, err := json.Marshal(map[string]any{"page_count": w.total, "doc_kind": "pdf", "pages": pages})
	if err != nil {
		return err
	}
	return json.Unmarshal(result, out)
}

func (w *resumeOCRWorker) count(number int) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.calls[number]
}

func TestLegacyDocumentDuplicateResumesOCRPastPageTwentyFive(t *testing.T) {
	const pageCount = 28
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "workspace.db")
	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	ctx := context.Background()
	repository := repo.New(store)
	course, err := repository.CreateCourse(ctx, "SCAN301", "Scanned lecture", "")
	if err != nil {
		t.Fatal(err)
	}
	lecture, err := repository.CreateLecture(ctx, course.ID, "Long scan", "live")
	if err != nil {
		t.Fatal(err)
	}
	original := []byte("%PDF-1.4\n% managed original used by the isolated OCR substitute")
	hash := fmt.Sprintf("%x", sha256.Sum256(original))
	sourceDir := filepath.Join(dir, "docs", course.ID)
	if err := os.MkdirAll(sourceDir, 0o750); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(sourceDir, hash+".pdf")
	if err := os.WriteFile(source, original, 0o600); err != nil {
		t.Fatal(err)
	}
	pages := make([]repo.DocumentPage, pageCount)
	for i := range pages {
		pages[i] = repo.DocumentPage{PageNo: i + 1, NeedsVision: true, VisionStatus: "text_only"}
	}
	pages[0].VisionStatus = "vision_api"
	pages[0].EnhancedMarkdown = "Already completed legacy scan."
	document, originalPages, err := repository.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, LectureID: lecture.ID, DocType: "slides", Title: "Long scan.pdf",
		FilePath: source, SHA256: hash, ParseStatus: "ready",
	}, pages)
	if err != nil {
		t.Fatal(err)
	}

	firstWorker := &resumeOCRWorker{total: pageCount, calls: make(map[int]int), blockAt: 15, blocked: make(chan struct{})}
	vault := secrets.NewVault()
	vault.Set(secrets.ProviderVision, "fixture-ocr-route")
	api := New(Dependencies{Store: store, Repo: repository, Vault: vault, DocWorker: firstWorker, DataDir: dir, Token: "tok-scan"})

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("lecture_id", lecture.ID); err != nil {
		t.Fatal(err)
	}
	file, err := form.CreateFormFile("file", "Long scan.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(original); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/courses/"+course.ID+"/documents", &body)
	req.Header.Set("Authorization", "Bearer tok-scan")
	req.Header.Set("Content-Type", form.FormDataContentType())
	response := httptest.NewRecorder()
	api.Handler().ServeHTTP(response, req)
	var upload struct {
		Document     repo.Document `json:"document"`
		Job          repo.Job      `json:"job"`
		QuoteID      string        `json:"quote_id"`
		Cost         float64       `json:"estimated_cost_cny"`
		Pending      int           `json:"pending_pages"`
		Deduplicated bool          `json:"deduplicated"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &upload) != nil ||
		!upload.Deduplicated || upload.Document.ID != document.ID {
		t.Fatalf("duplicate did not preserve the document: %d %s", response.Code, response.Body.String())
	}

	if upload.Job.State != "awaiting_confirmation" || upload.QuoteID == "" || upload.Pending != 27 || upload.Cost <= 0 {
		t.Fatal("missing quote", response.Body)
	}
	stopFirst := runOCRWorkerForTest(t, api)
	if firstWorker.count(2) != 0 {
		t.Fatal("attempt before approval")
	}
	approved := ocrAction(api, document.ID, "confirm-ocr", `{"quote_id":"`+upload.QuoteID+`","mode":"all"}`)
	if approved.Code != 202 {
		stopFirst()
		t.Fatal(approved.Code, approved.Body)
	}
	select {
	case <-firstWorker.blocked:
	case <-time.After(10 * time.Second):
		t.Fatal("processing did not reach the middle of the document")
	}
	stopFirst()
	checkpoint, err := repository.ListDocumentPages(ctx, document.ID)
	if err != nil {
		t.Fatal(err)
	}
	completed := 0
	for _, page := range checkpoint {
		if page.EnhancedMarkdown != "" {
			completed++
		}
	}
	if completed <= 1 || completed >= pageCount {
		t.Fatalf("expected a partial durable checkpoint, got %d/%d", completed, pageCount)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store, err = db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	repository = repo.New(store)
	secondWorker := &resumeOCRWorker{total: pageCount, calls: make(map[int]int)}
	api = New(Dependencies{Store: store, Repo: repository, Vault: vault, DocWorker: secondWorker, DataDir: dir, Token: "tok-scan"})
	stopSecond := runOCRWorkerForTest(t, api)
	deadline := time.Now().Add(10 * time.Second)
	for {
		job, found, err := repository.FindLatestJob(ctx, repo.DocumentProcessingJob, document.ID)
		if err != nil {
			t.Fatal(err)
		}
		if found && job.State == "done" {
			if job.ProgressCurrent != pageCount || job.ProgressTotal != pageCount {
				t.Fatalf("invalid completion: %+v", job)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("OCR did not resume to the last page: %+v", job)
		}
		time.Sleep(20 * time.Millisecond)
	}
	stopSecond()

	finished, err := repository.ListDocumentPages(ctx, document.ID)
	if err != nil || len(finished) != pageCount {
		t.Fatalf("final pages: %d %v", len(finished), err)
	}
	for i, page := range finished {
		if page.ID != originalPages[i].ID || page.PageNo != i+1 || page.EnhancedMarkdown == "" {
			t.Fatalf("page identity or OCR missing: %+v", page)
		}
		wantCalls := 1
		if checkpoint[i].EnhancedMarkdown != "" {
			wantCalls = 0
			if page.EnhancedMarkdown != checkpoint[i].EnhancedMarkdown {
				t.Fatalf("completed page %d was replaced", page.PageNo)
			}
		}
		if got := secondWorker.count(page.PageNo); got != wantCalls {
			t.Fatalf("page %d recognized %d times after restart, want %d", page.PageNo, got, wantCalls)
		}
	}
	if got, err := os.ReadFile(source); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("original changed: %v", err)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/documents/"+document.ID+"/process", nil)
	req.Header.Set("Authorization", "Bearer tok-scan")
	response = httptest.NewRecorder()
	api.Handler().ServeHTTP(response, req)
	if response.Code != http.StatusOK || !bytes.Contains(response.Body.Bytes(), []byte(`"parse_status":"ready"`)) {
		t.Fatalf("processing status: %d %s", response.Code, response.Body.String())
	}
}

func runOCRWorkerForTest(t *testing.T, api *Server) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		api.RunDocumentProcessing(ctx)
	}()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("document processor did not stop")
		}
	}
	t.Cleanup(stop)
	return stop
}

type documentWorkerFunc func(context.Context, string, any, map[string]string, any) error

func (f documentWorkerFunc) PostJSONWithHeaders(ctx context.Context, path string, payload any, headers map[string]string, out any) error {
	return f(ctx, path, payload, headers, out)
}

func TestDocumentProcessingFillsLegacyMissingBasePageWithoutReplacingSavedPages(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	repository := repo.New(store)
	course, err := repository.CreateCourse(ctx, "BATCH301", "Partial import", "")
	if err != nil {
		t.Fatal(err)
	}
	file := []byte("%PDF-1.4\n% isolated legacy gap fixture")
	hash := fmt.Sprintf("%x", sha256.Sum256(file))
	sourceDir := filepath.Join(dir, "docs", course.ID)
	if err := os.MkdirAll(sourceDir, 0o750); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(sourceDir, hash+".pdf")
	if err := os.WriteFile(source, file, 0o600); err != nil {
		t.Fatal(err)
	}
	document, pages, err := repository.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, DocType: "slides", Title: "Legacy gap.pdf",
		FilePath: source, SHA256: hash, ParseStatus: "ready",
	}, []repo.DocumentPage{
		{PageNo: 1, RawText: "Saved first page"},
		{PageNo: 3, RawText: "Saved last page with stable existing ID"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(ctx, "UPDATE documents SET page_count = 3 WHERE id = ?", document.ID); err != nil {
		t.Fatal(err)
	}
	parser := documentWorkerFunc(func(_ context.Context, path string, payload any, headers map[string]string, out any) error {
		request, ok := payload.(map[string]any)
		if !ok || path != "/v1/documents/parse" || request["text_only"] != true || request["page_start"] != 2 || len(headers) != 0 {
			return fmt.Errorf("expected local base parsing starting at the missing page 2")
		}
		return json.Unmarshal([]byte(`{"doc_kind":"pdf","page_count":3,"pages":[{"page_no":2,"raw_text":"Recovered middle page"},{"page_no":3,"raw_text":"Replacement text must not displace the saved last page"}]}`), out)
	})
	api := New(Dependencies{Store: store, Repo: repository, DocWorker: parser, DataDir: dir, Token: "tok-gap"})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/documents/"+document.ID+"/process", nil)
	req.Header.Set("Authorization", "Bearer tok-gap")
	response := httptest.NewRecorder()
	api.Handler().ServeHTTP(response, req)
	if response.Code != http.StatusAccepted {
		t.Fatalf("retry did not schedule a missing base page: %d %s", response.Code, response.Body.String())
	}

	stop := runOCRWorkerForTest(t, api)
	defer stop()
	deadline := time.Now().Add(5 * time.Second)
	for {
		doc, err := repository.GetDocument(ctx, document.ID)
		if err != nil {
			t.Fatal(err)
		}
		if doc.ParseStatus == "ready" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("missing page was not recovered: %+v", doc)
		}
		time.Sleep(20 * time.Millisecond)
	}
	recovered, err := repository.ListDocumentPages(ctx, document.ID)
	if err != nil || len(recovered) != 3 || recovered[1].RawText != "Recovered middle page" ||
		recovered[0].ID != pages[0].ID || recovered[2].ID != pages[1].ID || recovered[2].RawText != pages[1].RawText {
		t.Fatalf("legacy pages overwritten or missing: %+v %v", recovered, err)
	}
}

type unavailableParser struct{ calls int }

func (p *unavailableParser) PostJSONWithHeaders(context.Context, string, any, map[string]string, any) error {
	p.calls++
	return &worker.WorkerError{Status: 500, Code: "parse_failed"}
}
func TestDocumentTransientFailuresBackoffAndStop(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "docs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	c, _ := r.CreateCourse(ctx, "RETRY", "Class", "")
	parser := &unavailableParser{}
	api := New(Dependencies{Store: store, Repo: r, DataDir: dir, DocWorker: parser})
	doc, _, err := api.persistDocumentUpload(ctx, repo.Document{CourseID: c.ID, Title: "failed", DocType: "slides", SHA256: "original"}, nil, "", ".pdf", []byte("%PDF-original"))
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		j, _, _ := r.FindLatestJob(ctx, repo.DocumentProcessingJob, doc.ID)
		if api.processDocumentJob(ctx, j) {
			t.Fatal("failed page advanced")
		}
		if jobs, err := r.RunnableDocumentProcessingJobs(ctx); err != nil || len(jobs) != 0 {
			t.Fatal(i, jobs, err)
		}
		if _, err = store.DB().Exec("UPDATE jobs SET retry_at_ms=0 WHERE id=?", j.ID); err != nil {
			t.Fatal(err)
		}
	}
	j, _, _ := r.FindLatestJob(ctx, repo.DocumentProcessingJob, doc.ID)
	if j.State != "paused" || j.Attempts != 3 || parser.calls != 3 {
		t.Fatal(j)
	}
	if err = r.QueueDocumentProcessing(ctx, doc.ID); err != nil {
		t.Fatal(err)
	}
	j, _, _ = r.FindLatestJob(ctx, repo.DocumentProcessingJob, doc.ID)
	if j.State != "queued" || j.Attempts != 0 {
		t.Fatal(j)
	}
}

type rangeParser struct {
	entered, release chan struct{}
	first            sync.Once
}

func (p *rangeParser) PostJSONWithHeaders(ctx context.Context, path string, payload any, headers map[string]string, out any) error {
	wait := false
	p.first.Do(func() { wait = true; close(p.entered) })
	if wait {
		select {
		case <-p.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	raw, _ := json.Marshal(payload)
	var fields struct {
		Start int `json:"page_start"`
		Limit int `json:"page_limit"`
	}
	_ = json.Unmarshal(raw, &fields)
	var pages []repo.DocumentPage
	for i := fields.Start; i < fields.Start+fields.Limit && i <= 402; i++ {
		pages = append(pages, repo.DocumentPage{PageNo: i, RawText: "noise slide", CleanText: "slide", SlideTitle: "Math"})
	}
	data, _ := json.Marshal(map[string]any{"pages": pages, "page_count": 402})
	return json.Unmarshal(data, out)
}

func TestUploadRangeDoesNotHoldLockDuringParsing(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "ranges.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	c, _ := r.CreateCourse(t.Context(), "C", "Range", "")
	p := &rangeParser{entered: make(chan struct{}), release: make(chan struct{})}
	api := New(Dependencies{Store: store, Repo: r, DataDir: dir, DocWorker: p, Token: "range"})
	upload := func(start, end string) *httptest.ResponseRecorder {
		var b bytes.Buffer
		form := multipart.NewWriter(&b)
		_ = form.WriteField("page_from", start)
		_ = form.WriteField("page_to", end)
		file, _ := form.CreateFormFile("file", "test.pdf")
		_, _ = file.Write([]byte("%PDF-identical"))
		_ = form.Close()
		req := httptest.NewRequest("POST", "/api/v1/courses/"+c.ID+"/documents", &b)
		req.Header.Set("Content-Type", form.FormDataContentType())
		req.Header.Set("Authorization", "Bearer range")
		rec := httptest.NewRecorder()
		api.Handler().ServeHTTP(rec, req)
		return rec
	}
	first, second := make(chan *httptest.ResponseRecorder, 1), make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- upload("2", "4") }()
	select {
	case <-p.entered:
	case <-time.After(3 * time.Second):
		close(p.release)
		t.Fatal("no first request")
	}
	go func() { second <- upload("7", "8") }()
	var result *httptest.ResponseRecorder
	select {
	case result = <-second:
	case <-time.After(3 * time.Second):
		close(p.release)
		<-first
		<-second
		t.Fatal("second upload blocked")
	}
	close(p.release)
	if a := <-first; a.Code != 201 {
		t.Fatal(a.Code, a.Body)
	}
	var body struct {
		Pages []repo.DocumentPage `json:"pages"`
		Doc   repo.Document       `json:"document"`
	}
	if result.Code != 201 || json.Unmarshal(result.Body.Bytes(), &body) != nil || len(body.Pages) != 2 || body.Pages[0].PageNo != 7 || body.Pages[1].PageNo != 8 || body.Doc.PageCount != 2 {
		t.Fatal(result.Code, result.Body)
	}
	if got := upload("401", "402"); got.Code != 201 || json.Unmarshal(got.Body.Bytes(), &body) != nil || len(body.Pages) != 2 || body.Pages[1].CleanText != "slide" || body.Pages[1].SlideTitle != "Math" {
		t.Fatal(got.Code, got.Body)
	}
	req := httptest.NewRequest("GET", "/api/v1/documents/"+body.Doc.ID+"/pages/402/preview", nil)
	req.Header.Set("Authorization", "Bearer range")
	res := httptest.NewRecorder()
	api.Handler().ServeHTTP(res, req)
	if res.Code != 200 || !strings.Contains(res.Body.String(), "thumbnail_url") {
		t.Fatal(res.Code, res.Body)
	}
	if bad := upload("9", "7"); bad.Code != 400 {
		t.Fatal(bad.Code)
	}
	if again := upload("7", "8"); again.Code != 200 {
		t.Fatal(again.Code, again.Body)
	}
}
