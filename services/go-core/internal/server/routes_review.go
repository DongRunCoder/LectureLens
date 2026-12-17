package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repair"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

type WorkerHeaderCaller interface {
	PostJSONWithHeaders(ctx context.Context, path string, payload any, headers map[string]string, out any) error
}

func (s *Server) registerReviewRoutes() {
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/documents", s.requireAuth(s.handleUploadDocument))
	s.mux.HandleFunc("GET /api/v1/courses/{courseId}/documents", s.requireAuth(s.handleListDocuments))
	s.mux.HandleFunc("GET /api/v1/documents/{docId}/pages", s.requireAuth(s.handleListDocumentPages))
	s.mux.HandleFunc("DELETE /api/v1/documents/{docId}", s.requireAuth(s.handleDeleteDocument))

	s.mux.HandleFunc("GET /api/v1/lectures/{id}/review", s.requireAuth(s.handleGetLectureReview))
	s.mux.HandleFunc("POST /api/v1/lectures/{id}/repair", s.requireAuth(s.handleRunLectureRepair))
	s.mux.HandleFunc("PATCH /api/v1/lectures/{id}/settings", s.requireAuth(s.handlePatchLectureSettings))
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

	sum := sha256.Sum256(rawBytes)
	sumHex := hex.EncodeToString(sum[:])

	// SHA-256 deduplication avoids re-parsing and double Vision/LLM billing.
	if existing, found, err := s.deps.Repo.FindDocumentBySHA256(r.Context(), courseID, docType, sumHex); err == nil && found {
		pages, _ := s.deps.Repo.ListDocumentPages(r.Context(), existing.ID)
		writeJSON(w, http.StatusOK, map[string]any{"document": existing, "pages": pages, "deduplicated": true})
		return
	}

	filePath, _, err := writeAtomicAudioFile(s.docsDir(courseID), sumHex[:16]+ext, rawBytes)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "doc_write_failed", "保存本地文档失败。")
		return
	}

	workerCaller := s.deps.DocWorker
	if workerCaller == nil && s.deps.Worker != nil {
		workerCaller = s.deps.Worker
	}
	if workerCaller == nil {
		writeError(w, http.StatusServiceUnavailable, "worker_unavailable", "Python 文档解析 Worker 未就绪，请检查系统自检状态。")
		return
	}

	var parsed struct {
		DocKind      string `json:"doc_kind"`
		PageCount    int    `json:"page_count"`
		Pages        []struct {
			PageNo           int      `json:"page_no"`
			RawText          string   `json:"raw_text"`
			EnhancedMarkdown string   `json:"enhanced_markdown"`
			NeedsVision      bool     `json:"needs_vision"`
			VisionStatus     string   `json:"vision_status"`
			Keywords         []string `json:"keywords"`
		} `json:"pages"`
		VisionUsages []struct {
			Provider         string `json:"provider"`
			Model            string `json:"model"`
			PromptTokens     int64  `json:"prompt_tokens"`
			CompletionTokens int64  `json:"completion_tokens"`
		} `json:"vision_usages"`
	}
	headers := map[string]string{}
	if vKey, ok := s.deps.Vault.Get(secrets.ProviderVision); ok && strings.TrimSpace(vKey) != "" {
		headers["X-Vision-Api-Key"] = vKey
	}
	payload := map[string]any{
		"file_path":       filePath,
		"vision_base_url": os.Getenv("LECTURE_LENS_VISION_BASE_URL"),
		"vision_model":    os.Getenv("LECTURE_LENS_VISION_MODEL"),
	}
	if err := workerCaller.PostJSONWithHeaders(r.Context(), "/v1/documents/parse", payload, headers, &parsed); err != nil {
		_ = os.Remove(filePath)
		writeError(w, http.StatusBadRequest, "document_parse_failed", "文档解析失败：请确认文件未损坏、未加密且页数不超过 300 页。")
		return
	}

	// Record any Qwen / Vision API token usage into the local exact ledger.
	for _, u := range parsed.VisionUsages {
		cost, currency := llm.EstimateCost(u.Model, u.PromptTokens, 0, u.CompletionTokens)
		provider := u.Provider
		if provider == "" {
			provider = "qwen"
		}
		_, _ = s.deps.Repo.RecordUsage(r.Context(), repo.UsageLog{
			Provider: provider, Model: u.Model, FeatureTag: "ppt_vision",
			CourseID: courseID, LectureID: lectureID,
			PromptTokens: u.PromptTokens, CompletionTokens: u.CompletionTokens,
			EstimatedCost: cost, Currency: currency, Status: "ok",
		})
	}

	repoPages := make([]repo.DocumentPage, 0, len(parsed.Pages))
	for _, pg := range parsed.Pages {
		repoPages = append(repoPages, repo.DocumentPage{
			PageNo: pg.PageNo, RawText: pg.RawText, EnhancedMarkdown: pg.EnhancedMarkdown,
			NeedsVision: pg.NeedsVision, VisionStatus: pg.VisionStatus, Keywords: pg.Keywords,
		})
	}
	doc, savedPages, err := s.deps.Repo.CreateDocumentWithPages(r.Context(), repo.Document{
		CourseID: courseID, LectureID: lectureID, DocType: docType, Title: title,
		YearTerm: yearTerm, FilePath: filePath, SHA256: sumHex, ParseStatus: "ready",
	}, repoPages)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	extractedCount := 0
	if docType == "homework" || docType == "past_exam" || docType == "study_guide" {
		dsKey, _ := s.deps.Vault.Get(secrets.ProviderDeepSeek)
		if items, err := s.examEngine().ExtractDocumentItems(r.Context(), courseID, doc, savedPages, dsKey); err == nil {
			extractedCount = len(items)
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"document":        doc,
		"pages":           savedPages,
		"deduplicated":    false,
		"extracted_items": extractedCount,
	})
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
	doc, err := s.deps.Repo.GetDocument(r.Context(), r.PathValue("docId"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if err := s.deps.Repo.DeleteDocument(r.Context(), doc.ID); err != nil {
		writeRepoError(w, err)
		return
	}
	if doc.FilePath != "" {
		_ = os.Remove(doc.FilePath)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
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
	if activeDocID == "" && len(docs) > 0 {
		activeDocID = docs[0].ID
	}
	var pages []repo.DocumentPage
	var latestJob *repo.Job
	if activeDocID != "" {
		pages, _ = s.deps.Repo.ListDocumentPages(r.Context(), activeDocID)
		if j, found, err := s.deps.Repo.FindLatestJob(r.Context(), "ppt_repair", lecID+":"+activeDocID); err == nil && found {
			latestJob = &j
		}
	}
	if pages == nil {
		pages = []repo.DocumentPage{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"lecture":            lec,
		"summary_markdown":   summary,
		"documents":          docs,
		"active_document_id": activeDocID,
		"pages":              pages,
		"segments":           segments,
		"bookmarks":          bookmarks,
		"latest_job":         latestJob,
	})
}

func (s *Server) handleRunLectureRepair(w http.ResponseWriter, r *http.Request) {
	lecID := r.PathValue("id")
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var body struct {
		DocumentID string `json:"document_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.DocumentID) == "" {
		writeError(w, http.StatusBadRequest, "missing_document_id", "请先上传并选择要对齐的课件 PPT/PDF。")
		return
	}
	dsKey, _ := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	pipe := repair.NewPipeline(s.deps.Repo, s.deps.DeepSeek)
	res, err := pipe.RunLectureRepair(r.Context(), lecID, strings.TrimSpace(body.DocumentID), dsKey)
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
	if err := s.deps.Repo.SetLectureAutoDelete(r.Context(), r.PathValue("id"), body.AudioAutoDelete); err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"updated": true, "audio_auto_delete": body.AudioAutoDelete})
}

func (s *Server) handleRevertSegment(w http.ResponseWriter, r *http.Request) {
	if err := s.deps.Repo.RevertSegmentRepair(r.Context(), r.PathValue("id")); err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"reverted": true})
}

func (s *Server) handleVerifySegment(w http.ResponseWriter, r *http.Request) {
	if err := s.deps.Repo.VerifySegmentRepair(r.Context(), r.PathValue("id")); err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"verified": true})
}
