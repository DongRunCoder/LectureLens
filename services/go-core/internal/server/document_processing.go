package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/worker"
)

const documentBaseBatch = 16

var errInvalidDocumentOriginal = errors.New("document original cannot be parsed")

type parsedDocumentBatch struct {
	OCRRouteErrors map[string]bool     `json:"ocr_route_errors"`
	OCRAttempts    map[string]int      `json:"ocr_attempts"`
	PageCount      int                 `json:"page_count"`
	Pages          []repo.DocumentPage `json:"pages"`
	Usage          []ocrUsage          `json:"vision_usages"`
	SnapshotUsage  *ocrUsage           `json:"usage"`
	Attempts       []ocrUsage          `json:"attempts_usage"`
	OCRMarkdown    string              `json:"ocr_markdown"`
	ParseSource    string              `json:"parse_source"`
}

type documentOCRCheckpoint struct {
	After int `json:"after"`
}

func (s *Server) WakeDocumentProcessing() {
	notifyAudioWorker(s.documentAvailable)
}

func (s *Server) documentProcessingJob(ctx context.Context, id string) (*repo.Job, error) {
	job, found, err := s.deps.Repo.FindLatestJob(ctx, repo.DocumentProcessingJob, id)
	if err != nil || !found {
		return nil, err
	}
	return &job, nil
}

func (s *Server) handleGetDocumentProcessing(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("docId")
	doc, err := s.deps.Repo.GetDocument(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	job, err := s.documentProcessingJob(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	data, err := s.ocrInfo(r.Context(), doc, job)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, 200, data)
}

func (s *Server) handleResumeDocumentProcessing(w http.ResponseWriter, r *http.Request) {
	ctx, id := r.Context(), r.PathValue("docId")
	old, err := s.documentProcessingJob(ctx, id)
	if err == nil && old != nil && old.State == "paused" && old.PauseReason == "user" {
		_, err = s.deps.Repo.ControlJob(ctx, old.ID, "resume")
	} else if err == nil {
		err = s.deps.Repo.QueueDocumentProcessing(ctx, id)
	}
	if err != nil {
		writeRepoError(w, err)
		return
	}
	doc, err := s.deps.Repo.GetDocument(ctx, id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	job, err := s.documentProcessingJob(ctx, id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	status := http.StatusOK
	if job != nil && (job.State == "queued" || job.State == "running") {
		status = http.StatusAccepted
		s.WakeDocumentProcessing()
	}
	data, err := s.ocrInfo(ctx, doc, job)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, status, data)
}

func (s *Server) RunDocumentProcessing(ctx context.Context) {
	if s.deps.Repo == nil {
		return
	}
	// Check shutdown at work boundaries. Finish short SQLite operations
	// before returning so cancellation cannot strand an open row cursor.
	timer := time.NewTicker(3 * time.Second)
	defer timer.Stop()
	s.WakeDocumentProcessing()
	localOCR := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.documentAvailable:
		case <-timer.C:
		}
		hasLocalOCR := s.deps.Worker != nil && s.deps.Worker.Status().Capabilities["rapidocr"]
		if hasLocalOCR && !localOCR {
			_ = s.deps.Repo.ResumeDocumentOCRWithCredentials(context.WithoutCancel(ctx))
		}
		localOCR = hasLocalOCR
		jobs, err := s.deps.Repo.RunnableDocumentProcessingJobs(context.WithoutCancel(ctx))
		if err != nil {
			continue
		}
		// Each round does at most one base batch or bounded OCR round per document.
		// This leaves another document a turn after a slow provider request.
		for _, job := range jobs {
			if ctx.Err() != nil {
				return
			}
			if !s.claimDocument(job.TargetID) {
				continue
			}
			advanced := s.processDocumentJob(ctx, job)
			if latest, err := s.deps.Repo.GetJob(context.WithoutCancel(ctx), job.ID); err == nil && (latest.UpdatedAt != job.UpdatedAt || advanced || latest.State != job.State) {
				s.publishJob(latest)
			}
			s.documentClaims.Delete(job.TargetID)
			if advanced {
				s.WakeDocumentProcessing()
			}
		}
	}
}

func (s *Server) claimDocument(id string) bool {
	_, existing := s.documentClaims.LoadOrStore(id, struct{}{})
	return !existing
}

func (s *Server) processDocumentJob(ctx context.Context, queued repo.Job) bool {
	doc, err := s.deps.Repo.GetDocument(context.WithoutCancel(ctx), queued.TargetID)
	if err != nil {
		return false
	}
	job, err := s.documentProcessingJob(context.WithoutCancel(ctx), doc.ID)
	if err != nil || job == nil || (job.State != "queued" && job.State != "running") {
		return false
	}
	if doc.ParseStatus == "pending" {
		if err := s.parseDocumentBaseBatch(ctx, doc, *job); err != nil {
			s.recordDocumentFailure(ctx, *job, err)
			return false
		}
		s.extractFinishedDocumentLocally(ctx, doc.ID)
		return true
	}
	if doc.ParseStatus == "partial" {
		advanced, err := s.processOCRRound(ctx, doc, *job)
		if err != nil {
			s.recordDocumentFailure(ctx, *job, err)
		}
		if err == nil && advanced {
			s.extractFinishedDocumentLocally(ctx, doc.ID)
			return true
		}
	}
	return false
}

// A normal upload can return the base pages without waiting for network OCR.
// The original and job were committed already; interruption leaves the rest
// of the batches to the same background worker.
func (s *Server) processDocumentBase(ctx context.Context, doc repo.Document, job repo.Job) error {
	if job.ID == "" || !s.claimDocument(doc.ID) {
		return nil
	}
	defer s.documentClaims.Delete(doc.ID)
	for doc.ParseStatus == "pending" {
		if err := s.parseDocumentBaseBatch(ctx, doc, job); err != nil {
			s.recordDocumentFailure(ctx, job, err)
			return err
		}
		var err error
		doc, err = s.deps.Repo.GetDocument(ctx, doc.ID)
		if err != nil {
			return err
		}
		next, err := s.documentProcessingJob(ctx, doc.ID)
		if err != nil || next == nil {
			return err
		}
		job = *next
		s.publishJob(job)
	}
	return nil
}

func (s *Server) documentWorker() WorkerHeaderCaller {
	if s.deps.DocWorker != nil {
		return s.deps.DocWorker
	}
	if s.deps.Worker == nil {
		return nil
	}
	return s.deps.Worker
}

func (s *Server) parseDocumentBaseBatch(ctx context.Context, doc repo.Document, job repo.Job) error {
	caller := s.documentWorker()
	if caller == nil {
		return &worker.WorkerError{Status: http.StatusServiceUnavailable, Code: "worker_unavailable"}
	}
	source := s.reusableDocumentFile(doc)
	info, err := os.Lstat(source)
	if err != nil || !info.Mode().IsRegular() {
		_ = s.deps.Repo.FinishDocumentProcessing(ctx, job, "failed", "document_original_unavailable")
		return errInvalidDocumentOriginal
	}
	next, err := s.deps.Repo.NextDocumentBasePage(ctx, doc.ID)
	if err != nil {
		return err
	}
	if doc.PageCount > 0 && next >= doc.PageFrom+doc.PageCount {
		return s.deps.Repo.FinishDocumentProcessing(ctx, job, "running", "")
	}
	limit := documentBaseBatch
	if doc.PageTo > 0 {
		limit = min(limit, doc.PageTo-next+1)
	}
	var result parsedDocumentBatch
	err = caller.PostJSONWithHeaders(ctx, "/v1/documents/parse", map[string]any{
		"file_path": source, "text_only": true, "page_start": next, "page_limit": limit,
		"page_from": max(1, doc.PageFrom), "page_to": doc.PageTo,
	}, nil, &result)
	if err != nil {
		var workerErr *worker.WorkerError
		if errors.As(err, &workerErr) && workerErr.Status >= 400 && workerErr.Status < 500 && workerErr.Status != 429 {
			code, _ := documentValidationMessage(err)
			_ = s.deps.Repo.FinishDocumentProcessing(ctx, job, "failed", code)
			return fmt.Errorf("%w: %w", errInvalidDocumentOriginal, err)
		}
		return err
	}
	stop := min(result.PageCount+1, next+limit)
	if result.PageCount < next || doc.PageTo > result.PageCount || result.PageCount > 100000 || (doc.PageTo == 0 && result.PageCount-doc.PageFrom+1 > 300) || len(result.Pages) != stop-next {
		_ = s.deps.Repo.FinishDocumentProcessing(ctx, job, "failed", "document_parse_failed")
		return errInvalidDocumentOriginal
	}
	existing, err := s.deps.Repo.ListDocumentPages(ctx, doc.ID)
	if err != nil {
		return err
	}
	have := make(map[int]bool, len(existing))
	for _, page := range existing {
		have[page.PageNo] = true
	}
	pages := make([]repo.DocumentPage, 0, len(result.Pages))
	for i, page := range result.Pages {
		if page.PageNo != next+i {
			_ = s.deps.Repo.FinishDocumentProcessing(ctx, job, "failed", "document_parse_failed")
			return errInvalidDocumentOriginal
		}
		if !have[page.PageNo] {
			pages = append(pages, page)
		}
	}
	last := result.PageCount
	if doc.PageTo > 0 {
		last = doc.PageTo
	}
	return s.deps.Repo.SaveDocumentBase(ctx, job, pages, last-doc.PageFrom+1, nil)
}

func (s *Server) processDocumentOCRPage(ctx context.Context, doc repo.Document, job repo.Job, local bool, profile string) (advanced bool, err error) {
	caller := s.documentWorker()
	if caller == nil {
		return false, &worker.WorkerError{Status: 503, Code: "worker_unavailable"}
	}
	source := s.reusableDocumentFile(doc)
	info, err := os.Lstat(source)
	if err != nil || !info.Mode().IsRegular() {
		return false, s.deps.Repo.FinishDocumentProcessing(context.WithoutCancel(ctx), job, "paused", "document_original_unavailable")
	}
	var checkpoint documentOCRCheckpoint
	page, found, err := s.deps.Repo.ClaimOCRPage(context.WithoutCancel(ctx), job, 3*time.Minute)
	if err != nil {
		return false, err
	}
	if !found {
		return false, nil
	}
	committed := false
	defer func() {
		if !committed {
			_ = s.deps.Repo.ReturnOCRPage(context.WithoutCancel(ctx), page, err != nil && ctx.Err() == nil)
		}
	}()
	var ocr ocrRequest
	if !local {
		ocr = s.captureOCRRequest()
		if profile != s.ocrPrice(doc.ID).Profile {
			ocr.finish(nil, nil)
			return false, repo.ErrResultInputsChanged
		}
	}
	ocr.current = func() error {
		latest, e := s.deps.Repo.GetJob(context.WithoutCancel(ctx), job.ID)
		if e != nil {
			return e
		}
		if latest.Generation != job.Generation || latest.State != "queued" && latest.State != "running" {
			return repo.ErrResultInputsChanged
		}
		return ctx.Err()
	}

	if len(ocr.targets) == 0 && s.deps.DocWorker == nil && s.deps.Worker != nil {
		workerStatus := s.deps.Worker.Status()
		if workerStatus.State != "ready" {
			return false, &worker.WorkerError{Status: 503, Code: "worker_unavailable"}
		}
		if !workerStatus.Capabilities["rapidocr"] {
			return false, s.deps.Repo.FinishDocumentProcessing(context.WithoutCancel(ctx), job, "paused", "ocr_unavailable")
		}
	}
	result, err := s.runOCR(ctx, ocr, "/v1/documents/parse", map[string]any{
		"file_path": source, "page_numbers": []int{page.PageNo}, "high_resolution": page.Generation > 0,
		"vision_base_url": os.Getenv("LECTURE_LENS_VISION_BASE_URL"),
	}, doc, job.ID)
	if reason := repo.SpendPause(err); reason != "" {
		return false, s.deps.Repo.FinishDocumentProcessing(context.WithoutCancel(ctx), job, "paused", reason)
	}
	if err != nil {
		return false, err
	}
	if len(result.Pages) != 1 || result.Pages[0].PageNo != page.PageNo {
		return false, s.deps.Repo.FinishDocumentProcessing(context.WithoutCancel(ctx), job, "paused", "ocr_incomplete")
	}
	recognized := result.Pages[0]
	page.EnhancedMarkdown = strings.TrimSpace(recognized.EnhancedMarkdown)
	if page.EnhancedMarkdown == "" {
		return false, &worker.WorkerError{Status: 503, Code: "ocr_empty"}
	}
	page.VisionStatus = recognized.VisionStatus
	if len(page.Keywords) == 0 && len(recognized.Keywords) != 0 {
		page.Keywords = recognized.Keywords
	}
	checkpoint.After = page.PageNo
	nextCheckpoint, _ := json.Marshal(checkpoint)
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := s.deps.Repo.SaveDocumentOCRPage(context.WithoutCancel(ctx), job, page, string(nextCheckpoint), ocr.guard); err != nil {
		return false, err
	}
	committed = true
	return true, nil
}

func (s *Server) recordDocumentFailure(ctx context.Context, job repo.Job, err error) {
	if ctx.Err() != nil || errors.Is(err, errInvalidDocumentOriginal) || errors.Is(err, repo.ErrNotFound) {
		return
	}
	var we *worker.WorkerError
	code := "document_worker_error"
	if errors.Is(err, repo.ErrResultInputsChanged) {
		code = "document_inputs_changed"
	}
	if errors.As(err, &we) {
		if we.Status >= 400 && we.Status < 500 && we.Status != 408 && we.Status != 429 {
			_ = s.deps.Repo.FinishDocumentProcessing(context.WithoutCancel(ctx), job, "failed", "document_parse_failed")
			return
		}
		if we.Code == "worker_unavailable" {
			code = "worker_unavailable"
		}
	}
	_ = s.deps.Repo.RetryDocument(context.WithoutCancel(ctx), job, code)
}

func documentHasExamItems(doc repo.Document) bool {
	return doc.DocType == "homework" || doc.DocType == "past_exam" || doc.DocType == "study_guide"
}

func (s *Server) extractProcessedDocumentItems(ctx context.Context, doc repo.Document, pages []repo.DocumentPage) int {
	if !documentHasExamItems(doc) {
		return 0
	}
	key, _ := s.resolveChatKey()
	items, _ := s.examEngine().ExtractDocumentItems(ctx, doc.CourseID, doc, pages, key)
	return len(items)
}

func (s *Server) extractFinishedDocumentLocally(ctx context.Context, id string) {
	doc, err := s.deps.Repo.GetDocument(context.WithoutCancel(ctx), id)
	if err != nil || doc.ParseStatus != "ready" || !documentHasExamItems(doc) {
		return
	}
	pages, err := s.deps.Repo.ListDocumentPages(context.WithoutCancel(ctx), doc.ID)
	if err == nil {
		_, _ = s.examEngine().ExtractDocumentItems(ctx, doc.CourseID, doc, pages, "")
	}
}

func (s *Server) publishJob(job repo.Job) {
	if s.deps.Hub == nil {
		return
	}
	progress := map[string]any{
		"job_id": job.ID, "job_type": job.JobType, "target_id": job.TargetID,
		"state": job.State, "progress_current": job.ProgressCurrent, "progress_total": job.ProgressTotal,
		"generation": job.Generation, "error_code": job.ErrorCode, "pause_reason": job.PauseReason,
	}
	s.deps.Hub.Publish("job_progress", progress)
	if job.JobType == repo.DocumentProcessingJob {
		progress["document_id"] = job.TargetID
		s.deps.Hub.Publish("document_progress", progress)
	}
}

// Reserve only the route about to be dispatched.
func (s *Server) reserveOCR(ctx context.Context, ocr ocrRequest, doc repo.Document, job string) (map[string]repo.UsageLog, error) {
	pending := map[string]repo.UsageLog{}
	for _, t := range ocr.targets {
		row := repo.UsageLog{Provider: t.route.Provider, Model: t.route.Model, RequestKind: "batch", Capability: "ocr", FeatureTag: "ppt_vision", CourseID: doc.CourseID, LectureID: doc.LectureID, UsageSource: "missing"}
		if err := llm.ReserveAttempt(ctx, s.deps.Repo, &row, job, 16384, 2400); err != nil {
			for _, p := range pending {
				_ = s.deps.Repo.ReleaseUnsent(context.Background(), p.AttemptID)
			}
			return nil, err
		}
		pending[row.Provider+":"+row.Model] = row
	}
	return pending, nil
}

func documentValidationMessage(err error) (string, string) {
	var we *worker.WorkerError
	if errors.As(err, &we) {
		switch we.Code {
		case "encrypted_pdf":
			return we.Code, "PDF 已加密，请解锁后重新导入。"
		case "oversized_page":
			return we.Code, "页面尺寸或文本过大，请拆分后重新导入。"
		case "invalid_page_number", "page_limit_exceeded":
			return we.Code, "请在原件页码范围内选取最多 300 页。"
		}
	}
	return "document_parse_failed", "无法解析文档，请确认文件完整，并选取最多 300 页。"
}
