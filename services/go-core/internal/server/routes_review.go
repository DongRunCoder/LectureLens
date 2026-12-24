package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/repair"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

type WorkerHeaderCaller interface {
	PostJSONWithHeaders(ctx context.Context, path string, payload any, headers map[string]string, out any) error
}

func (s *Server) registerReviewRoutes() {
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/documents", s.requireAuth(s.handleUploadDocument))
	s.mux.HandleFunc("GET /api/v1/courses/{courseId}/documents", s.requireAuth(s.handleListDocuments))
	s.registerPagePreviews()
	s.mux.HandleFunc("POST /api/v1/documents/{docId}/{operation}", s.requireAuth(s.handleOCRControl))
	s.mux.HandleFunc("POST /api/v1/documents/{docId}/pages/{pageNo}/rescan", s.requireAuth(s.handleOCRControl))
	s.mux.HandleFunc("GET /api/v1/documents/{docId}/pages", s.requireAuth(s.handleListDocumentPages))
	s.mux.HandleFunc("GET /api/v1/documents/{docId}/process", s.requireAuth(s.handleGetDocumentProcessing))
	s.mux.HandleFunc("POST /api/v1/documents/{docId}/process", s.requireAuth(s.handleResumeDocumentProcessing))
	s.mux.HandleFunc("DELETE /api/v1/documents/{docId}", s.requireAuth(s.handleDeleteDocument))

	s.mux.HandleFunc("GET /api/v1/lectures/{id}/review", s.requireAuth(s.handleGetLectureReview))
	s.mux.HandleFunc("POST /api/v1/lectures/{id}/summary", s.requireAuth(s.handleQueueSummary))
	s.mux.HandleFunc("POST /api/v1/lectures/{id}/repair", s.requireAuth(s.handleRunLectureRepair))
	s.mux.HandleFunc("PATCH /api/v1/lectures/{id}/settings", s.requireAuth(s.handlePatchLectureSettings))
	s.mux.HandleFunc("PATCH /api/v1/segments/{id}", s.requireAuth(s.handleEditSegment))
	s.mux.HandleFunc("POST /api/v1/segments/{id}/revert", s.requireAuth(s.handleRevertSegment))
	s.mux.HandleFunc("POST /api/v1/segments/{id}/verify", s.requireAuth(s.handleVerifySegment))
}

func (s *Server) docsDir(courseID string) string {
	base := s.deps.DataDir
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "docs", filepath.Base(courseID))
}

func detectDocExt(raw []byte) (string, bool) {
	if len(raw) < 5 {
		return "", false
	}
	if bytes.HasPrefix(raw, []byte("%PDF-")) {
		return ".pdf", true
	}
	if bytes.HasPrefix(raw, []byte{'P', 'K', 0x03, 0x04}) {
		return ".pptx", true
	}
	return "", false
}

func (s *Server) handleUploadDocument(w http.ResponseWriter, r *http.Request) {
	courseID := r.PathValue("courseId")
	r.Body = http.MaxBytesReader(w, r.Body, 60*1024*1024)
	if err := r.ParseMultipartForm(32 * 1024 * 1024); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_multipart", "文档上传表单无效或超出 60MB 限制。")
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing_file", "请选择 .pptx 或 .pdf 文档。")
		return
	}
	defer file.Close()

	rawBytes, err := io.ReadAll(io.LimitReader(file, 60*1024*1024))
	if err != nil || len(rawBytes) < 8 {
		writeError(w, http.StatusBadRequest, "invalid_file", "文档为空或读取失败。")
		return
	}
	ext, ok := detectDocExt(rawBytes)
	if !ok {
		writeError(w, http.StatusBadRequest, "unsupported_document", "仅支持标准 .pptx 幻灯片或 .pdf 文件（按魔数校验）。")
		return
	}

	docType := strings.TrimSpace(r.FormValue("doc_type"))
	if docType == "" {
		docType = "slides"
	}
	lectureID := strings.TrimSpace(r.FormValue("lecture_id"))
	yearTerm := strings.TrimSpace(r.FormValue("year_term"))
	title := strings.TrimSpace(r.FormValue("title"))
	if title == "" {
		title = filepath.Base(header.Filename)
	}

	from, to := 1, 0
	for k, dst := range map[string]*int{"page_from": &from, "page_to": &to} {
		if value := strings.TrimSpace(r.FormValue(k)); value != "" {
			n, err := strconv.Atoi(value)
			if err != nil || n < 1 || n > 100000 {
				writeError(w, 400, "invalid_page_range", "原始页码须在 1 到 100000 之间，每次最多导入 300 页。")
				return
			}
			*dst = n
		}
	}
	sum := sha256.Sum256(rawBytes)
	doc := repo.Document{
		CourseID: courseID, LectureID: lectureID, DocType: docType, Title: title,
		PageFrom: from, PageTo: to, ReplaceDocumentID: strings.TrimSpace(r.FormValue("replace_document_id")),
		YearTerm: yearTerm, SHA256: hex.EncodeToString(sum[:]), ParseStatus: "ready",
	}
	if err := s.deps.Repo.ValidateDocumentUpload(r.Context(), doc); err != nil {
		writeRepoError(w, err)
		return
	}
	doc, pages, duplicate, err := s.acceptUpload(r.Context(), doc, ext, rawBytes)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if duplicate {
		if err := s.deps.Repo.QueueDocumentProcessing(r.Context(), doc.ID); err != nil {
			writeRepoError(w, err)
			return
		}
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Prefer")), "respond-async") {
		job, _ := s.documentProcessingJob(r.Context(), doc.ID)
		if job != nil && job.State != "done" {
			s.WakeDocumentProcessing()
			data, err := s.ocrInfo(r.Context(), doc, job)
			if err != nil {
				writeRepoError(w, err)
				return
			}
			data["pages"], data["deduplicated"] = pages, duplicate
			writeJSON(w, 202, data)
			return
		}
	}
	defer s.WakeDocumentProcessing()
	doc, err = s.deps.Repo.GetDocument(r.Context(), doc.ID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if doc.ParseStatus == "pending" {
		job, _, err := s.deps.Repo.FindLatestJob(r.Context(), repo.DocumentProcessingJob, doc.ID)
		if err != nil {
			writeRepoError(w, err)
			return
		}
		if err := s.processDocumentBase(r.Context(), doc, job); errors.Is(err, errInvalidDocumentOriginal) {
			code, message := documentValidationMessage(err)
			writeError(w, 400, code, message)
			return
		}
		doc, err = s.deps.Repo.GetDocument(r.Context(), doc.ID)
		if err != nil {
			writeRepoError(w, err)
			return
		}
		pages, err = s.deps.Repo.ListDocumentPages(r.Context(), doc.ID)
		if err != nil {
			writeRepoError(w, err)
			return
		}
	}
	s.writeUploadedDocument(w, r, doc, pages, duplicate)
}

// Only serialize duplicate detection and the reference to the original.
// Parsing, model calls and response writes run outside both file locks.
func (s *Server) acceptUpload(ctx context.Context, doc repo.Document, ext string, raw []byte) (repo.Document, []repo.DocumentPage, bool, error) {
	s.documentUploadMu.Lock()
	defer s.documentUploadMu.Unlock()
	doc, pages, found, duplicate, err := s.reuseDocumentUpload(ctx, doc, ext, raw)
	if err != nil || found {
		return doc, pages, duplicate, err
	}
	s.storageFilesMu.Lock()
	defer s.storageFilesMu.Unlock()
	saved, pages, err := s.persistDocumentUpload(ctx, doc, nil, "", ext, raw)
	return saved, pages, false, err
}
func (s *Server) reuseDocumentUpload(ctx context.Context, requested repo.Document, ext string, rawBytes []byte) (repo.Document, []repo.DocumentPage, bool, bool, error) {
	s.storageFilesMu.Lock()
	defer s.storageFilesMu.Unlock()
	if err := s.deps.Repo.ValidateDocumentUpload(ctx, requested); err != nil {
		return requested, nil, false, false, err
	}
	existing, found, err := s.deps.Repo.FindReusableDocument(ctx, requested)
	if err != nil || !found {
		return requested, nil, false, false, err
	}
	pages, err := s.deps.Repo.ListDocumentPages(ctx, existing.ID)
	if err != nil {
		return requested, nil, false, false, err
	}
	reusedPath := s.reusableDocumentFile(existing)
	if (requested.ReplaceDocumentID == "" || existing.ReplaceDocumentID == requested.ReplaceDocumentID || existing.ID == requested.ReplaceDocumentID) && existing.LectureID == requested.LectureID && existing.DocType == requested.DocType && reusedPath != "" {
		// Old versions could unlink a still-referenced original. A re-upload repairs it.
		_, err := s.ensureDocumentOriginal(requested, reusedPath, ext, rawBytes)
		return existing, pages, true, true, err
	}
	if existing.ParseStatus == "pending" || existing.ParseStatus == "failed" {
		pages = nil
	}
	doc, pages, err := s.persistDocumentUpload(ctx, requested, pages, reusedPath, ext, rawBytes)
	return doc, pages, true, false, err
}

func (s *Server) reusableDocumentFile(doc repo.Document) string {
	dir, err := filepath.Abs(s.docsDir(doc.CourseID))
	if err != nil || doc.FilePath == "" {
		return ""
	}
	file, err := filepath.Abs(doc.FilePath)
	if err != nil || filepath.Dir(file) != dir {
		return ""
	}
	return file
}

func (s *Server) ensureDocumentOriginal(doc repo.Document, reusablePath, ext string, rawBytes []byte) (string, error) {
	if reusablePath == "" {
		reusablePath = filepath.Join(s.docsDir(doc.CourseID), doc.SHA256+ext)
	}
	if st, err := os.Lstat(reusablePath); err == nil {
		if !st.Mode().IsRegular() || st.Size() != int64(len(rawBytes)) {
			return "", fmt.Errorf("document original differs from the uploaded content")
		}
		original, err := os.ReadFile(reusablePath)
		if err != nil {
			return "", err
		}
		if bytes.Equal(original, rawBytes) {
			return reusablePath, nil
		}
		return "", fmt.Errorf("document original differs from the uploaded content")
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	file, _, err := writeAtomicAudioFile(filepath.Dir(reusablePath), filepath.Base(reusablePath), rawBytes)
	return file, err
}

// persistDocumentUpload runs under storageFilesMu to serialize the creation of
// a new reference with deletion and collection of the shared original.
func (s *Server) persistDocumentUpload(ctx context.Context, doc repo.Document, pages []repo.DocumentPage, reusablePath, ext string, rawBytes []byte) (repo.Document, []repo.DocumentPage, error) {
	if err := s.deps.Repo.ValidateDocumentUpload(ctx, doc); err != nil {
		return repo.Document{}, nil, err
	}
	file, err := s.ensureDocumentOriginal(doc, reusablePath, ext, rawBytes)
	if err != nil {
		return repo.Document{}, nil, err
	}
	doc.FilePath = file
	saved, savedPages, err := s.deps.Repo.CreateUploadedDocument(ctx, doc, pages)
	if err != nil {
		s.discardUnreferencedUpload(ctx, file)
	}
	return saved, savedPages, err
}

func (s *Server) writeUploadedDocument(w http.ResponseWriter, r *http.Request, doc repo.Document, savedPages []repo.DocumentPage, duplicate bool) {
	extractedCount := 0
	if !duplicate && doc.ParseStatus == "ready" {
		extractedCount = s.extractProcessedDocumentItems(r.Context(), doc, savedPages)
		if documentHasExamItems(doc) {
			if current, e := s.deps.Repo.GetDocument(r.Context(), doc.ID); e == nil {
				doc = current
			}
		}
	}
	job, _ := s.documentProcessingJob(r.Context(), doc.ID)
	status := http.StatusCreated
	if duplicate {
		status = http.StatusOK
	}
	data, err := s.ocrInfo(r.Context(), doc, job)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	data["pages"], data["deduplicated"], data["extracted_items"] = savedPages, duplicate, extractedCount
	writeJSON(w, status, data)
}

func (s *Server) handleListDocuments(w http.ResponseWriter, r *http.Request) {
	items, err := s.deps.Repo.ListDocuments(r.Context(), r.PathValue("courseId"), r.URL.Query().Get("lecture_id"), r.URL.Query().Get("doc_type"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"documents": items})
}

func (s *Server) handleListDocumentPages(w http.ResponseWriter, r *http.Request) {
	pages, err := s.deps.Repo.ListDocumentPages(r.Context(), r.PathValue("docId"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pages": pages})
}

func (s *Server) handleDeleteDocument(w http.ResponseWriter, r *http.Request) {
	s.storageFilesMu.Lock()
	defer s.storageFilesMu.Unlock()
	if err := s.deps.Repo.DeleteDocument(r.Context(), r.PathValue("docId")); err != nil {
		writeRepoError(w, err)
		return
	}
	s.writeDeletionResult(w)
}

func (s *Server) handleGetLectureReview(w http.ResponseWriter, r *http.Request) {
	lecID := r.PathValue("id")
	lec, err := s.deps.Repo.GetLecture(r.Context(), lecID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	summary, _ := s.deps.Repo.GetLectureSummary(r.Context(), lecID)
	docs, _ := s.deps.Repo.ListDocuments(r.Context(), lec.CourseID, lec.ID, "slides")
	segments, _ := s.deps.Repo.ListTranscriptSegments(r.Context(), lecID)
	bookmarks, _ := s.deps.Repo.ListBookmarks(r.Context(), lecID)

	activeDocID := r.URL.Query().Get("document_id")
	if activeDocID != "" && !slices.ContainsFunc(docs, func(doc repo.Document) bool { return doc.ID == activeDocID }) {
		historical, loadErr := s.deps.Repo.GetDocument(r.Context(), activeDocID)
		if loadErr != nil || historical.CourseID != lec.CourseID || historical.DocType != "slides" || historical.LectureID != "" && historical.LectureID != lecID {
			writeError(w, http.StatusBadRequest, "invalid_document", "所选课件不属于当前课时。")
			return
		}
		docs = append(docs, historical)
	}
	if activeDocID == "" && len(docs) > 0 {
		activeDocID = docs[0].ID
	}
	var pages []repo.DocumentPage
	var latestJob *repo.Job
	var documentJob *repo.Job
	if activeDocID != "" {
		pages, _ = s.deps.Repo.ListDocumentPages(r.Context(), activeDocID)
		if j, found, err := s.deps.Repo.FindLatestJob(r.Context(), "ppt_repair", lecID+":"+activeDocID); err == nil && found {
			latestJob = &j
		}
		documentJob, _ = s.documentProcessingJob(r.Context(), activeDocID)
	}
	structured, repairID, _ := s.deps.Repo.SummaryData(r.Context(), lecID)
	var summaryJob *repo.Job
	if j, found, _ := s.deps.Repo.FindLatestJob(r.Context(), repo.SummaryJob, lecID); found {
		summaryJob = &j
	}
	if repairID != "" {
		if j, e := s.deps.Repo.GetJob(r.Context(), repairID); e == nil && j.TargetID == lecID+":"+activeDocID {
			local := repair.AnnotateReview(pages, j)
			if len(structured) <= 2 {
				structured, _ = json.Marshal(local)
			}
		}
	}
	if pages == nil {
		pages = []repo.DocumentPage{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"lecture":          lec,
		"summary_markdown": summary, "summary_structured": structured, "summary_job": summaryJob,
		"documents":          docs,
		"active_document_id": activeDocID,
		"pages":              pages,
		"segments":           segments,
		"bookmarks":          bookmarks,
		"latest_job":         latestJob,
		"document_job":       documentJob,
	})
}

func (s *Server) handleRunLectureRepair(w http.ResponseWriter, r *http.Request) {
	lecID := r.PathValue("id")
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var body struct {
		repair.Options
		DocumentID string `json:"document_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.DocumentID) == "" {
		writeError(w, http.StatusBadRequest, "missing_document_id", "请先上传并选择要对齐的课件 PPT/PDF。")
		return
	}
	async := strings.EqualFold(strings.TrimSpace(r.Header.Get("Prefer")), "respond-async")
	pipe := repair.NewPipeline(s.deps.Repo, s.deps.DeepSeek)
	job, err := pipe.Schedule(r.Context(), lecID, strings.TrimSpace(body.DocumentID), body.Options, !async)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if async {
		s.publishJob(job)
		writeJSON(w, 202, map[string]any{"job_id": job.ID, "job": job})
		return
	}
	res, err := s.executeRepair(r.Context(), pipe, job)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handlePatchLectureSettings(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4*1024)
	var body struct {
		AudioAutoDelete bool `json:"audio_auto_delete"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_payload", "课时设置参数无效。")
		return
	}
	if body.AudioAutoDelete {
		writeError(w, http.StatusConflict, "audio_cleanup_retired", "精修会保留原声录音。需要清理时，请在课程工作区删除课时。")
		return
	}
	if err := s.deps.Repo.SetLectureAutoDelete(r.Context(), r.PathValue("id"), false); err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"updated": true, "audio_auto_delete": false})
}

func (s *Server) handleEditSegment(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Revision *int64 `json:"repair_revision"`
		Text     string `json:"repaired_text"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&body) != nil || body.Revision == nil {
		writeRepoError(w, repo.ErrInvalidInput)
		return
	}
	err := s.deps.Repo.EditSegment(r.Context(), r.PathValue("id"), *body.Revision, body.Text)
	if errors.Is(err, repo.ErrRepairRevisionConflict) {
		writeError(w, 409, "repair_revision_changed", "字幕已更新，请刷新并核对最新版本。")
		return
	}
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"updated": true, "repair_revision": *body.Revision + 1, "is_user_verified": true})
}

func (s *Server) handleRevertSegment(w http.ResponseWriter, r *http.Request) {
	s.handleRepairDecision(w, r, s.deps.Repo.RevertSegmentRepair, "reverted")
}

func (s *Server) handleVerifySegment(w http.ResponseWriter, r *http.Request) {
	s.handleRepairDecision(w, r, s.deps.Repo.VerifySegmentRepair, "verified")
}

func (s *Server) handleRepairDecision(w http.ResponseWriter, r *http.Request, decide func(context.Context, string, int64) error, result string) {
	r.Body = http.MaxBytesReader(w, r.Body, 4*1024)
	var body struct {
		Revision *int64 `json:"repair_revision"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Revision == nil || *body.Revision <= 0 {
		writeError(w, http.StatusBadRequest, "repair_revision_required", "请刷新精修结果后确认或还原当前版本。")
		return
	}
	if err := decide(r.Context(), r.PathValue("id"), *body.Revision); errors.Is(err, repo.ErrRepairRevisionConflict) {
		writeError(w, http.StatusConflict, "repair_revision_changed", "精修结果已更新，请核对最新字幕后再操作。")
		return
	} else if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{result: true})
}

func (s *Server) processRepair(ctx context.Context, id string) {
	p := repair.NewPipeline(s.deps.Repo, s.deps.DeepSeek)
	j, err := p.Claim(ctx, id)
	if err == nil {
		_, _ = s.executeRepair(ctx, p, j)
	}
}
func (s *Server) executeRepair(parent context.Context, p *repair.Pipeline, j repo.Job) (repair.RunResult, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	k := batchKey{j.ID, j.Generation}
	s.batchCancels.Store(k, cancel)
	defer s.batchCancels.Delete(k)
	key, _ := s.resolveChatKey()
	out, err := p.Execute(ctx, j, key, s.publishJob)
	if err == nil && out.Job.State == "done" && key != "" {
		lecture, _, _ := strings.Cut(j.TargetID, ":")
		if next, e := s.deps.Repo.QueueSummary(context.WithoutCancel(ctx), lecture, j.ID); e == nil {
			s.publishJob(next)
		}
	}
	return out, err
}

func (s *Server) handleQueueSummary(w http.ResponseWriter, r *http.Request) {
	j, err := s.deps.Repo.QueueSummary(r.Context(), r.PathValue("id"), "")
	if err != nil {
		writeRepoError(w, err)
		return
	}
	s.publishJob(j)
	writeJSON(w, 202, map[string]any{"job_id": j.ID, "job": j})
}
func (s *Server) processSummary(parent context.Context, id string) {
	r := s.deps.Repo
	db := context.WithoutCancel(parent)
	j, err := r.ClaimJob(db, id, 15*time.Minute)
	if err != nil {
		return
	}
	s.publishJob(j)
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	defer cancel()
	k := batchKey{j.ID, j.Generation}
	s.batchCancels.Store(k, context.CancelFunc(cancel))
	defer s.batchCancels.Delete(k)
	revision := s.deps.Vault.ChatRevision()
	key, ok := s.resolveChatKey()
	var in repo.SummaryInput
	reason, state := "missing_credentials", "failed"
	if ok && json.Unmarshal([]byte(j.Parameters), &in) == nil {
		md, structured, e := repair.NewPipeline(r, s.deps.DeepSeek).GenerateSummary(ctx, in, key)
		reason = "summary_unavailable"
		if e == nil {
			next, e := r.StoreSummary(db, j, in, md, structured, func(commit func() error) error { return s.deps.Vault.GuardChat(revision, commit) })
			if e == nil {
				s.publishJob(next)
				return
			}
			reason = "summary_stale"
		} else if code := repo.SpendPause(e); code != "" {
			reason, state = code, "paused"
		}
	}
	if next, e := r.CommitJobStep(db, j, repo.JobStep{State: state, Reason: reason}, nil); e == nil {
		s.publishJob(next)
	}
}
