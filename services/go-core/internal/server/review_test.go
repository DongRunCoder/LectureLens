package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

type stubDocWorker struct {
	sawVisionHeader string
	calls           int
	separateOCR     bool
}

func (s *stubDocWorker) PostJSONWithHeaders(_ context.Context, _ string, payload any, headers map[string]string, out any) error {
	s.calls++
	s.sawVisionHeader = headers["X-Vision-Api-Key"]
	pages := []repo.DocumentPage{
		{PageNo: 1, RawText: "Eigenvalues and eigenvectors", VisionStatus: "none", Keywords: []string{"eigenvalues"}},
		{PageNo: 2, EnhancedMarkdown: `$$A v = \lambda v$$`, NeedsVision: true, VisionStatus: "vision_api", Keywords: []string{"lambda"}},
	}
	usage := []map[string]any{
		{"provider": "qwen", "model": "qwen-vl-plus", "prompt_tokens": 420, "completion_tokens": 60},
	}
	if s.separateOCR {
		var request struct {
			TextOnly    bool  `json:"text_only"`
			PageNumbers []int `json:"page_numbers"`
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &request); err != nil {
			return err
		}
		if request.TextOnly {
			if len(headers) > 0 {
				return fmt.Errorf("local parsing received cloud credentials")
			}
			pages[1].EnhancedMarkdown, pages[1].VisionStatus = "", "text_only"
			usage = nil
		} else {
			if len(request.PageNumbers) != 1 || request.PageNumbers[0] != 2 {
				return fmt.Errorf("expected OCR only for page 2")
			}
			pages = pages[1:]
		}
	}
	raw, err := json.Marshal(map[string]any{
		"doc_kind": "pdf", "page_count": 2, "pages": pages, "vision_usages": usage,
	})
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func TestDocumentUploadDedupRepairReviewAndOriginalPlayback(t *testing.T) {
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "review.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	r := repo.New(store)
	vault := secrets.NewVault()
	vault.Set(secrets.ProviderVision, "sk-qwen-secret")
	vault.Set(secrets.ProviderDeepSeek, "sk-ds-secret")

	var replacement atomic.Bool
	dsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		var payload struct {
			Segments []struct {
				ID string `json:"id"`
			} `json:"segments"`
		}
		_ = json.Unmarshal([]byte(body.Messages[1].Content), &payload)
		repairs := make([]map[string]any, 0, len(payload.Segments))
		for _, seg := range payload.Segments {
			candidate, translation, confidence := "Eigenvalues satisfy A v equals lambda v.", "特征值满足 Av = λv。", 0.93
			if replacement.Load() {
				candidate, translation, confidence = "Quantum claims discard every matrix operation.", "量子结论完全无视矩阵运算。", 0.99
			}
			repairs = append(repairs, map[string]any{
				"id": seg.ID, "repaired_text": candidate,
				"zh": translation, "confidence": confidence,
				"diffs": []map[string]string{{"from": "Igenvalues", "to": "Eigenvalues", "reason": "依据 Slide 1 术语修正"}},
			})
		}
		content, _ := json.Marshal(map[string]any{"repairs": repairs, "beyond_slides": "教授补充：特征值为 0 说明矩阵奇异。"})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   "deepseek-chat",
			"choices": []map[string]any{{"message": map[string]any{"content": string(content)}}},
			"usage":   map[string]any{"prompt_tokens": 180, "prompt_cache_hit_tokens": 0, "completion_tokens": 70},
		})
	}))
	defer dsSrv.Close()

	docWorker := &stubDocWorker{separateOCR: true}
	api := New(Dependencies{
		Store:     store,
		Repo:      r,
		DeepSeek:  llm.NewDeepSeekClient(dsSrv.URL, r),
		DocWorker: docWorker,
		Vault:     vault,
		DataDir:   tmp,
		Token:     "tok-rev",
	})
	ts := httptest.NewServer(api.Handler())
	defer ts.Close()

	course, _ := r.CreateCourse(context.Background(), "MATH 201", "Linear Algebra", "2026 Fall")
	lec, _ := r.CreateLecture(context.Background(), course.ID, "Week 5 Eigenvalues", "live")
	if err := r.SetLectureAutoDelete(context.Background(), lec.ID, true); err != nil {
		t.Fatal(err)
	}
	rawAudio := importWAV(5000)
	mediaDir := api.mediaDir(lec.ID)
	if err := os.MkdirAll(mediaDir, 0o750); err != nil {
		t.Fatal(err)
	}
	audioPath := filepath.Join(mediaDir, "original.wav")
	if err := os.WriteFile(audioPath, rawAudio, 0o600); err != nil {
		t.Fatal(err)
	}
	chunk, err := r.UpsertAudioChunk(context.Background(), repo.AudioChunk{
		LectureID: lec.ID, SeqIndex: 0, StartMS: 15000, EndMS: 20000, FilePath: audioPath, ASRStatus: "done",
	})
	if err != nil {
		t.Fatal(err)
	}
	segs, _ := r.InsertTranscriptSegments(context.Background(), lec.ID, []repo.TranscriptSegment{
		{ChunkID: chunk.ID, StartMS: 16750, EndMS: 19250, RawText: "Igenvalues satisfy A v equals lambda v."},
	})

	uploadPDF := func() (int, map[string]any) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("doc_type", "slides")
		_ = mw.WriteField("lecture_id", lec.ID)
		fw, _ := mw.CreateFormFile("file", "week5.pdf")
		_, _ = fw.Write([]byte("%PDF-1.4\n%fake-pdf-body"))
		_ = mw.Close()

		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/courses/"+course.ID+"/documents", &buf)
		req.Header.Set("Authorization", "Bearer tok-rev")
		req.Header.Set("Content-Type", mw.FormDataContentType())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("upload failed: %v", err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// Base parsing is local and exposes the pending OCR step.
	code1, out1 := uploadPDF()
	if code1 != http.StatusCreated || docWorker.sawVisionHeader != "" {
		t.Fatalf("first upload failed: code=%d header=%q out=%+v", code1, docWorker.sawVisionHeader, out1)
	}
	docMap := out1["document"].(map[string]any)
	docID := docMap["id"].(string)
	usage, err := r.GetUsageSummary(context.Background(), course.ID)
	if err != nil || usage.AllTime.PromptTokens != 0 || docMap["parse_status"] != "partial" {
		t.Fatalf("base parse used OCR or reported completion: usage=%+v out=%+v err=%v", usage.AllTime, out1, err)
	}

	stopProcessing := runOCRWorkerForTest(t, api)
	deadline := time.Now().Add(5 * time.Second)
	for {
		job, found, err := r.FindLatestJob(context.Background(), repo.DocumentProcessingJob, docID)
		usage, usageErr := r.GetUsageSummary(context.Background(), course.ID)
		if err != nil || usageErr != nil {
			t.Fatalf("load OCR results: %v %v", err, usageErr)
		}
		if found && job.State == "done" && usage.AllTime.PromptTokens == 420 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("OCR did not complete and record usage: %+v %+v", job, usage.AllTime)
		}
		time.Sleep(20 * time.Millisecond)
	}
	stopProcessing()
	if docWorker.sawVisionHeader != "sk-qwen-secret" {
		t.Fatal("background OCR did not receive the configured credential")
	}

	code2, out2 := uploadPDF()
	if code2 != http.StatusOK || out2["deduplicated"] != true || docWorker.calls != 2 {
		t.Fatalf("expected SHA-256 deduplication after OCR, got code=%d calls=%d out=%+v", code2, docWorker.calls, out2)
	}

	post := func(path, body string, status int) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, ts.URL+path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer tok-rev")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != status {
			t.Fatalf("POST %s: status %d, want %d", path, resp.StatusCode, status)
		}
	}
	repairPath := "/api/v1/lectures/" + lec.ID + "/repair"
	repairPayload := fmt.Sprintf(`{"document_id":%q}`, docID)
	post(repairPath, repairPayload, http.StatusOK)

	// Fetch unified review state.
	revReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/lectures/"+lec.ID+"/review", nil)
	revReq.Header.Set("Authorization", "Bearer tok-rev")
	revResp, _ := http.DefaultClient.Do(revReq)
	var reviewOut struct {
		SummaryMarkdown string                   `json:"summary_markdown"`
		Pages           []repo.DocumentPage      `json:"pages"`
		Segments        []repo.TranscriptSegment `json:"segments"`
	}
	_ = json.NewDecoder(revResp.Body).Decode(&reviewOut)
	revResp.Body.Close()
	if len(reviewOut.Pages) != 2 || len(reviewOut.Segments) != 1 || reviewOut.Segments[0].RepairedText == "" {
		t.Fatalf("unexpected review state: %+v", reviewOut)
	}

	ctx := context.Background()
	segmentPath := "/api/v1/segments/" + segs[0].ID
	initial := reviewOut.Segments[0]
	if initial.ChunkID != chunk.ID || initial.StartMS != segs[0].StartMS || initial.EndMS != segs[0].EndMS {
		t.Fatalf("repair changed the playback time: %+v", initial)
	}
	assertPlayback := func(rangeHeader string, expectedStatus int, expectedBytes []byte) {
		t.Helper()
		request, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/lectures/"+lec.ID+"/audio/"+chunk.ID, nil)
		request.Header.Set("Authorization", "Bearer tok-rev")
		if rangeHeader != "" {
			request.Header.Set("Range", rangeHeader)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		contents, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != expectedStatus || response.Header.Get("X-Audio-Start-Ms") != "15000" || !bytes.Equal(contents, expectedBytes) {
			t.Fatalf("original playback: HTTP %d start=%q bytes=%d, %v", response.StatusCode, response.Header.Get("X-Audio-Start-Ms"), len(contents), err)
		}
	}
	assertPlayback("", http.StatusOK, rawAudio)
	assertPlayback("bytes=44-47", http.StatusPartialContent, rawAudio[44:48])
	initialPayload := fmt.Sprintf(`{"repair_revision":%d}`, initial.RepairRevision)
	post(segmentPath+"/verify", "{}", http.StatusBadRequest)
	post(segmentPath+"/verify", initialPayload, http.StatusOK)
	post(repairPath, repairPayload, http.StatusOK)
	same, err := r.ListTranscriptSegments(ctx, lec.ID)
	if err != nil || !same[0].IsUserVerified || same[0].RepairRevision != initial.RepairRevision {
		t.Fatalf("unchanged repair should preserve verification: %+v, %v", same, err)
	}
	replacement.Store(true)
	post(repairPath, repairPayload, http.StatusOK)
	protected, err := r.ListTranscriptSegments(ctx, lec.ID)
	if err != nil || !protected[0].IsUserVerified || protected[0].RepairedText != initial.RepairedText || protected[0].RepairRevision != initial.RepairRevision {
		t.Fatal("verified edit changed", protected, err)
	}
	post(segmentPath+"/revert", initialPayload, http.StatusOK)
	post(repairPath, repairPayload, http.StatusOK)
	post(segmentPath+"/verify", initialPayload, http.StatusConflict)
	post(segmentPath+"/revert", initialPayload, http.StatusConflict)
	updated, err := r.ListTranscriptSegments(ctx, lec.ID)
	if err != nil || updated[0].IsUserVerified || updated[0].RepairRevision <= initial.RepairRevision || updated[0].RepairConfidence != 0.65 {
		t.Fatalf("changed repair should clear approval and advance revision: %+v, %v", updated, err)
	}
	assertEvidence := func(expected bool) {
		t.Helper()
		matching, err := r.SearchCourseKnowledge(ctx, course.ID, "quantum", 8)
		if err != nil || (len(matching) > 0) != expected {
			t.Fatalf("search quantum: %+v, %v, want hit=%v", matching, err, expected)
		}
		evidence, err := r.ListEvidenceSegments(ctx, lec.ID)
		if err != nil || (evidence[0].RepairedText == updated[0].RepairedText) != expected {
			t.Fatalf("trusted transcript: %+v, %v, want candidate=%v", evidence, err, expected)
		}
	}
	assertEvidence(false)
	updatedPayload := fmt.Sprintf(`{"repair_revision":%d}`, updated[0].RepairRevision)
	post(segmentPath+"/verify", updatedPayload, http.StatusOK)
	assertEvidence(true)
	post(segmentPath+"/revert", updatedPayload, http.StatusOK)
	assertEvidence(false)

	patchReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/lectures/"+lec.ID+"/settings", bytes.NewReader([]byte(`{"audio_auto_delete":true}`)))
	patchReq.Header.Set("Authorization", "Bearer tok-rev")
	patchReq.Header.Set("Content-Type", "application/json")
	patchResp, _ := http.DefaultClient.Do(patchReq)
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusConflict {
		t.Fatalf("old client could enable deletion again: %d", patchResp.StatusCode)
	}
	assertPlayback("", http.StatusOK, rawAudio)
}

func TestManualSegmentCASClearsTranslationsAndReplacesExamples(t *testing.T) {
	api, r, l := isolatedRecording(t)
	ctx := t.Context()
	segs, e := r.InsertTranscriptSegments(ctx, l.ID, []repo.TranscriptSegment{{RawText: "The I can value matters", ZhTranslation: "过时", EndMS: 1324}})
	if e != nil {
		t.Fatal(e)
	}
	id := segs[0].ID
	edit := func(rev int, text string, code int) {
		data, _ := json.Marshal(map[string]any{"repair_revision": rev, "repaired_text": text})
		req := httptest.NewRequest("PATCH", "/api/v1/segments/"+id, bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer fixture")
		w := httptest.NewRecorder()
		api.Handler().ServeHTTP(w, req)
		if w.Code != code {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	edit(0, "  ", 400)
	edit(0, "The Eigenvalue matters", 200)
	edit(0, "stale", 409)
	edit(1, "The Eigenspace matters", 200)
	rev := int64(2)
	if e := r.ApplySegmentRepairs(ctx, []repo.SegmentRepair{{SegmentID: id, ExpectedRevision: &rev, RepairedText: "automatic"}}); e != nil && !errors.Is(e, repo.ErrRepairRevisionConflict) {
		t.Fatal(e)
	}
	segs, _ = r.ListTranscriptSegments(ctx, l.ID)
	got := segs[0]
	if !got.IsUserVerified || got.RawText != "The I can value matters" || got.RepairedText != "The Eigenspace matters" || got.ZhTranslation != "" || got.RepairZhTranslation != "" || got.EndMS != 1324 || got.RepairRevision != 2 {
		t.Fatal(got)
	}
	var rule string
	if e = api.deps.Store.DB().QueryRow("SELECT c.correction FROM accent_examples a JOIN accent_corrections c ON c.id=a.correction_id WHERE a.segment_id=?", id).Scan(&rule); e != nil || rule != "Eigenspace" {
		t.Fatal(rule, e)
	}
	if hit, e := r.SearchCourseKnowledge(ctx, l.CourseID, "Eigenvalue", 4); e != nil || len(hit) != 0 {
		t.Fatal(hit, e)
	}
	if hit, e := r.SearchCourseKnowledge(ctx, l.CourseID, "Eigenspace", 4); e != nil || len(hit) != 1 {
		t.Fatal(hit, e)
	}
	if err := r.RevertSegmentRepair(ctx, id, 2); err != nil {
		t.Fatal(err)
	}
	var n int
	if e = api.deps.Store.DB().QueryRow("SELECT count(*) FROM accent_examples WHERE segment_id=?", id).Scan(&n); e != nil || n != 0 {
		t.Fatal(n, e)
	}
}

func TestAsyncRangeRepairSkipsOffSlideAndClearsOldPage(t *testing.T) {
	api, r, l := isolatedRecording(t)
	ctx := t.Context()
	doc, pages, err := r.CreateDocumentWithPages(ctx, repo.Document{CourseID: l.CourseID, LectureID: l.ID, DocType: "slides", Title: "slides", SHA256: "abc"}, []repo.DocumentPage{{PageNo: 1, RawText: "AI"}, {PageNo: 2, RawText: "Other"}})
	if err != nil {
		t.Fatal(err)
	}
	segs, e := r.InsertTranscriptSegments(ctx, l.ID, []repo.TranscriptSegment{{RawText: "AI", EndMS: 1000}, {RawText: "Other", StartMS: 1000, EndMS: 2200}})
	if e != nil {
		t.Fatal(e)
	}
	_ = r.AlignTranscriptSegments(ctx, map[string]string{segs[1].ID: pages[1].ID})
	body, _ := json.Marshal(map[string]any{"document_id": doc.ID, "page_from": 1, "page_to": 1})
	req := httptest.NewRequest("POST", "/api/v1/lectures/"+l.ID+"/repair", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer fixture")
	req.Header.Set("Prefer", "respond-async")
	w := httptest.NewRecorder()
	api.Handler().ServeHTTP(w, req)
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	var out struct {
		ID string `json:"job_id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	api.processRepair(ctx, out.ID)
	j, err := r.GetJob(ctx, out.ID)
	segs, _ = r.ListTranscriptSegments(ctx, l.ID)
	if err != nil || j.ProgressTotal != 1 || j.State != "paused" || segs[0].SlidePageID != pages[0].ID || !segs[1].OffSlide || segs[1].SlidePageID != "" {
		t.Fatal(j, err, segs)
	}
}

func TestSummaryCanFailOrBecomeStaleAfterRepair(t *testing.T) {
	api, r, l := isolatedRecording(t)
	ctx := t.Context()
	doc, _, err := r.CreateDocumentWithPages(ctx, repo.Document{CourseID: l.CourseID, LectureID: l.ID, DocType: "slides", Title: "slides", SHA256: "summary"}, []repo.DocumentPage{{PageNo: 1, RawText: "intro"}})
	if err != nil {
		t.Fatal(err)
	}
	repairJob, err := r.CreateLectureRepairJob(ctx, l.ID, doc.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.CompleteLectureRepair(ctx, l.ID, repairJob.ID, 1, "local", "{}"); err != nil {
		t.Fatal(err)
	}
	j, err := r.QueueSummary(ctx, l.ID, repairJob.ID)
	if err != nil {
		t.Fatal(err)
	}
	api.processSummary(ctx, j.ID)
	if got, e := r.GetLectureSummary(ctx, l.ID); e != nil || got != "local" {
		t.Fatal(got, e)
	}
	if prior, e := r.GetJob(ctx, repairJob.ID); e != nil || prior.State != "done" {
		t.Fatal(prior, e)
	}
	old, err := r.QueueSummary(ctx, l.ID, repairJob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.CompleteLectureRepair(ctx, l.ID, repairJob.ID, 1, "newer", "{}"); err != nil {
		t.Fatal(err)
	}
	api.processSummary(ctx, old.ID)
	if got, e := r.GetLectureSummary(ctx, l.ID); e != nil || got != "newer" {
		t.Fatal(got, e)
	}
}

func TestSummaryWindowsAndMalformedOutput(t *testing.T) {
	api, r, l := isolatedRecording(t)
	ctx := t.Context()
	pages := make([]repo.DocumentPage, 61)
	for i := range pages {
		pages[i] = repo.DocumentPage{PageNo: i + 1, RawText: "intro", CleanText: strings.Repeat("幻灯片内容", 150)}
	}
	doc, _, err := r.CreateDocumentWithPages(ctx, repo.Document{CourseID: l.CourseID, LectureID: l.ID, DocType: "slides", Title: "slides", SHA256: "large"}, pages)
	if err != nil {
		t.Fatal(err)
	}
	parent, _ := r.CreateLectureRepairJob(ctx, l.ID, doc.ID, 61)
	if err = r.CompleteLectureRepair(ctx, l.ID, parent.ID, 61, "safe", "{}"); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []llm.ChatMessage }
		if e := json.NewDecoder(r.Body).Decode(&body); e != nil || len(body.Messages[1].Content) > 24000 {
			t.Error("unbounded summary")
		}
		text := `{"title_zh":"概述","summary_zh":"课程重点"}`
		if calls.Add(1) == 1 {
			text = "bad json"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": text}}}})
	}))
	defer up.Close()
	api.deps.Vault.Set(secrets.ProviderDeepSeek, "fixture")
	api.deps.DeepSeek = llm.NewDeepSeekClient(up.URL, r)
	for _, want := range []string{"failed", "done"} {
		job, e := r.QueueSummary(ctx, l.ID, parent.ID)
		if e != nil {
			t.Fatal(e)
		}
		api.processSummary(ctx, job.ID)
		j, _ := r.GetJob(ctx, job.ID)
		md, _ := r.GetLectureSummary(ctx, l.ID)
		if j.State != want || want == "failed" && md != "safe" || want == "done" && strings.Count(md, "## 概述") != 11 {
			t.Fatal(j, md)
		}
	}
}
