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
	Usage          []struct {
		Provider         string `json:"provider"`
		Model            string `json:"model"`
		PromptTokens     int64  `json:"prompt_tokens"`
		CompletionTokens int64  `json:"completion_tokens"`
	} `json:"vision_usages"`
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
	writeJSON(w, http.StatusOK, map[string]any{"document": doc, "job": job})
}

func (s *Server) handleResumeDocumentProcessing(w http.ResponseWriter, r *http.Request) {
	ctx, id := r.Context(), r.PathValue("docId")
	if err := s.deps.Repo.QueueDocumentProcessing(ctx, id); err != nil {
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
	writeJSON(w, status, map[string]any{"document": doc, "job": job})
}

func (s *Server) RunDocumentProcessing(ctx context.Context) {
	if s.deps.Repo == nil {
		return
	}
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
			_ = s.deps.Repo.ResumeDocumentOCRWithCredentials(ctx)
		}
		localOCR = hasLocalOCR
		jobs, err := s.deps.Repo.RunnableDocumentProcessingJobs(ctx)
		if err != nil {
			continue
		}
		// Each round does at most one base batch or OCR page per document.
		// This leaves another document a turn after a slow provider request.
		for _, job := range jobs {
			if ctx.Err() != nil {
				return
			}
			if !s.claimDocument(job.TargetID) {
				continue
			}
			advanced := s.processDocumentJob(ctx, job)
			if latest, err := s.deps.Repo.GetJob(ctx, job.ID); err == nil && (latest.UpdatedAt != job.UpdatedAt || advanced || latest.State != job.State) {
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
	doc, err := s.deps.Repo.GetDocument(ctx, queued.TargetID)
	if err != nil {
		return false
	}
	job, err := s.documentProcessingJob(ctx, doc.ID)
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
		advanced, err := s.processDocumentOCRPage(ctx, doc, *job)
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
	}, nil, &result)
	if err != nil {
		var workerErr *worker.WorkerError
		if errors.As(err, &workerErr) && workerErr.Status >= 400 && workerErr.Status < 500 && workerErr.Status != 429 {
			_ = s.deps.Repo.FinishDocumentProcessing(ctx, job, "failed", "document_parse_failed")
			return errInvalidDocumentOriginal
		}
		return err
	}
	stop := min(result.PageCount+1, next+limit)
	if result.PageCount < next || doc.PageTo > result.PageCount || result.PageCount > 300 || len(result.Pages) != stop-next {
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

func (s *Server) processDocumentOCRPage(ctx context.Context, doc repo.Document, job repo.Job) (bool, error) {
	caller := s.documentWorker()
	if caller == nil {
		return false, &worker.WorkerError{Status: 503, Code: "worker_unavailable"}
	}
	source := s.reusableDocumentFile(doc)
	info, err := os.Lstat(source)
	if err != nil || !info.Mode().IsRegular() {
		return false, s.deps.Repo.FinishDocumentProcessing(ctx, job, "paused", "document_original_unavailable")
	}
	var result parsedDocumentBatch
	ocr := s.captureOCRRequest()
	defer func() { ocr.finish(result.OCRAttempts, result.OCRRouteErrors) }()
	headers, guard := ocr.headers, ocr.guard
	if len(headers) == 0 && s.deps.DocWorker == nil && s.deps.Worker != nil {
		workerStatus := s.deps.Worker.Status()
		if workerStatus.State != "ready" {
			return false, &worker.WorkerError{Status: 503, Code: "worker_unavailable"}
		}
		if !workerStatus.Capabilities["rapidocr"] {
			return false, s.deps.Repo.FinishDocumentProcessing(ctx, job, "paused", "ocr_unavailable")
		}
	}
	var checkpoint documentOCRCheckpoint
	page, found, err := s.deps.Repo.ClaimOCRPage(ctx, job, 3*time.Minute)
	if err != nil {
		return false, err
	}
	if !found {
		return false, nil
	}
	committed := false
	defer func() {
		if !committed {
			_ = s.deps.Repo.ReleaseOCRPage(context.WithoutCancel(ctx), page)
		}
	}()
	if err := ocr.admit(ctx, s.quota, "batch"); err != nil {
		return false, err
	}
	reservations, err := s.reserveOCR(ctx, ocr, doc, job.ID)
	if reason := repo.SpendPause(err); reason != "" {
		return false, s.deps.Repo.FinishDocumentProcessing(ctx, job, "paused", reason)
	}
	if err != nil {
		return false, err
	}
	err = caller.PostJSONWithHeaders(ctx, "/v1/documents/parse", map[string]any{
		"file_path": source, "page_numbers": []int{page.PageNo},
		"vision_base_url": os.Getenv("LECTURE_LENS_VISION_BASE_URL"),
		"vision_model":    os.Getenv("LECTURE_LENS_VISION_MODEL"),
	}, headers, &result)
	s.accountOCR(doc, reservations, result, err)
	if err != nil {
		return false, err
	}
	if len(result.Pages) != 1 || result.Pages[0].PageNo != page.PageNo {
		return false, s.deps.Repo.FinishDocumentProcessing(ctx, job, "paused", "ocr_incomplete")
	}
	recognized := result.Pages[0]
	page.EnhancedMarkdown = strings.TrimSpace(recognized.EnhancedMarkdown)
	if page.EnhancedMarkdown == "" {
		return false, &worker.WorkerError{Status: 503, Code: "ocr_empty"}
	}
	page.VisionStatus = recognized.VisionStatus
	if len(recognized.Keywords) != 0 {
		page.Keywords = recognized.Keywords
	}
	checkpoint.After = page.PageNo
	nextCheckpoint, _ := json.Marshal(checkpoint)
	if err := s.deps.Repo.SaveDocumentOCRPage(ctx, job, page, string(nextCheckpoint), guard); err != nil {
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
			_ = s.deps.Repo.FinishDocumentProcessing(ctx, job, "failed", "document_parse_failed")
			return
		}
		if we.Code == "worker_unavailable" {
			code = "worker_unavailable"
		}
	}
	_ = s.deps.Repo.RetryDocument(ctx, job, code)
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
	doc, err := s.deps.Repo.GetDocument(ctx, id)
	if err != nil || doc.ParseStatus != "ready" || !documentHasExamItems(doc) {
		return
	}
	pages, err := s.deps.Repo.ListDocumentPages(ctx, doc.ID)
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

// The legacy worker can try more than one model on a page. Reserve each
// possible paid attempt before dispatch and release only known unused routes.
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
func (s *Server) accountOCR(doc repo.Document, pending map[string]repo.UsageLog, result parsedDocumentBatch, workerErr error) {
	ctx := context.Background()
	for _, u := range result.Usage {
		id := u.Provider + ":" + u.Model
		row, ok := pending[id]
		if !ok {
			row = repo.UsageLog{Provider: u.Provider, Model: u.Model, RequestKind: "batch", Capability: "ocr", FeatureTag: "ppt_vision", CourseID: doc.CourseID, LectureID: doc.LectureID}
		}
		row.UsageSource = "provider"
		row.PromptTokens = u.PromptTokens
		row.CompletionTokens = u.CompletionTokens
		llm.PriceAttempt(s.deps.Repo, &row)
		_, _ = s.deps.Repo.RecordUsage(ctx, row)
		delete(pending, id)
	}
	for id, row := range pending {
		status, attempted := result.OCRAttempts[id]
		if !attempted && workerErr == nil && len(result.OCRAttempts) > 0 {
			_ = s.deps.Repo.ReleaseUnsent(ctx, row.AttemptID)
			continue
		}
		if !attempted && row.AttemptID == "" {
			continue
		}
		row.Status = "unknown"
		if status == 200 {
			row.Status = "ok"
		} else if status > 0 {
			row.Status = fmt.Sprintf("http_%d", status)
		}
		llm.PriceAttempt(s.deps.Repo, &row)
		_, _ = s.deps.Repo.RecordUsage(ctx, row)
	}
}
