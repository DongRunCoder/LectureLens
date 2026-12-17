package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/dongruncoder/lecture-lens/go-core/internal/study"
)

func (s *Server) registerStudyRoutes() {
	s.mux.HandleFunc("POST /api/v1/lectures/{id}/snapshots", s.requireAuth(s.handleUploadSnapshot))
	s.mux.HandleFunc("GET /api/v1/lectures/{id}/snapshots", s.requireAuth(s.handleListSnapshots))
	s.mux.HandleFunc("GET /api/v1/lectures/{id}/snapshots/{snapId}/image", s.requireAuth(s.handleServeSnapshotImage))

	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/preclass-prep", s.requireAuth(s.handlePreclassPrep))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/qa", s.requireAuth(s.handleGroundedQA))
	s.mux.HandleFunc("POST /api/v1/courses/{courseId}/email-draft", s.requireAuth(s.handleDraftEmail))
	s.mux.HandleFunc("GET /api/v1/courses/{courseId}/export/cheatsheet", s.requireAuth(s.handleExportCheatSheet))
	s.mux.HandleFunc("GET /api/v1/courses/{courseId}/export/anki.csv", s.requireAuth(s.handleExportAnki))
}

func (s *Server) snapshotsDir(lectureID string) string {
	base := s.deps.DataDir
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "snapshots", filepath.Base(lectureID))
}

func detectImageExt(raw []byte) (string, bool) {
	if len(raw) < 12 {
		return "", false
	}
	switch {
	case bytes.HasPrefix(raw, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}):
		return ".png", true
	case bytes.HasPrefix(raw, []byte{0xFF, 0xD8, 0xFF}):
		return ".jpg", true
	case bytes.HasPrefix(raw, []byte("RIFF")) && bytes.Equal(raw[8:12], []byte("WEBP")):
		return ".webp", true
	default:
		return "", false
	}
}

func (s *Server) handleUploadSnapshot(w http.ResponseWriter, r *http.Request) {
	lec, err := s.deps.Repo.GetLecture(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 15*1024*1024)
	if err := r.ParseMultipartForm(15 * 1024 * 1024); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_multipart", "黑板截图表单无效或超出 15MB 限制。")
		return
	}
	tsMS, _ := strconv.ParseInt(r.FormValue("timestamp_ms"), 10, 64)
	if tsMS < 0 {
		tsMS = 0
	}
	file, _, err := r.FormFile("image")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing_image", "请上传黑板/课件截图图片。")
		return
	}
	defer file.Close()

	rawBytes, err := io.ReadAll(io.LimitReader(file, 15*1024*1024))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_image", "读取图片失败。")
		return
	}
	ext, ok := detectImageExt(rawBytes)
	if !ok {
		writeError(w, http.StatusBadRequest, "unsupported_image", "仅支持 PNG / JPEG / WebP 格式图片。")
		return
	}

	existing, _ := s.deps.Repo.ListSnapshots(r.Context(), lec.ID)
	filePath, _, err := writeAtomicAudioFile(s.snapshotsDir(lec.ID), fmt.Sprintf("snap-%04d%s", len(existing)+1, ext), rawBytes)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "snapshot_write_failed", "保存黑板截图失败。")
		return
	}

	ocrMarkdown := ""
	parseSource := "saved_only"
	workerCaller := s.deps.DocWorker
	if workerCaller == nil && s.deps.Worker != nil {
		workerCaller = s.deps.Worker
	}
	if workerCaller != nil {
		var ocrOut struct {
			OCRMarkdown string `json:"ocr_markdown"`
			ParseSource string `json:"parse_source"`
			Usage       *struct {
				Provider         string `json:"provider"`
				Model            string `json:"model"`
				PromptTokens     int64  `json:"prompt_tokens"`
				CompletionTokens int64  `json:"completion_tokens"`
			} `json:"usage"`
		}
		headers := map[string]string{}
		if vKey, ok := s.deps.Vault.Get(secrets.ProviderVision); ok && strings.TrimSpace(vKey) != "" {
			headers["X-Vision-Api-Key"] = vKey
		}
		payload := map[string]any{
			"image_path":      filePath,
			"vision_base_url": os.Getenv("LECTURE_LENS_VISION_BASE_URL"),
			"vision_model":    os.Getenv("LECTURE_LENS_VISION_MODEL"),
		}
		if err := workerCaller.PostJSONWithHeaders(r.Context(), "/v1/ocr/image", payload, headers, &ocrOut); err == nil {
			ocrMarkdown = strings.TrimSpace(ocrOut.OCRMarkdown)
			if ocrOut.ParseSource != "" {
				parseSource = ocrOut.ParseSource
			}
			if ocrOut.Usage != nil {
				cost, currency := llm.EstimateCost(ocrOut.Usage.Model, ocrOut.Usage.PromptTokens, 0, ocrOut.Usage.CompletionTokens)
				provider := ocrOut.Usage.Provider
				if provider == "" {
					provider = "qwen"
				}
				_, _ = s.deps.Repo.RecordUsage(r.Context(), repo.UsageLog{
					Provider: provider, Model: ocrOut.Usage.Model, FeatureTag: "snapshot_ocr",
					CourseID: lec.CourseID, LectureID: lec.ID,
					PromptTokens: ocrOut.Usage.PromptTokens, CompletionTokens: ocrOut.Usage.CompletionTokens,
					EstimatedCost: cost, Currency: currency, Status: "ok",
				})
			}
		}
	}

	snap, err := s.deps.Repo.CreateSnapshot(r.Context(), repo.Snapshot{
		LectureID: lec.ID, TimestampMS: tsMS, ImagePath: filePath,
		OCRMarkdown: ocrMarkdown, ParseSource: parseSource,
	})
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, snap)
}

func (s *Server) handleListSnapshots(w http.ResponseWriter, r *http.Request) {
	items, err := s.deps.Repo.ListSnapshots(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshots": items})
}

func (s *Server) handleServeSnapshotImage(w http.ResponseWriter, r *http.Request) {
	lecID := r.PathValue("id")
	snap, err := s.deps.Repo.GetSnapshot(r.Context(), lecID, r.PathValue("snapId"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	expectedDir, _ := filepath.Abs(s.snapshotsDir(lecID))
	actualPath, _ := filepath.Abs(snap.ImagePath)
	if !strings.HasPrefix(actualPath, expectedDir+string(os.PathSeparator)) {
		writeError(w, http.StatusForbidden, "forbidden_path", "截图路径受限。")
		return
	}
	f, err := os.Open(actualPath)
	if err != nil {
		writeError(w, http.StatusNotFound, "snapshot_missing", "截图文件不存在。")
		return
	}
	defer f.Close()
	stat, _ := f.Stat()
	http.ServeContent(w, r, filepath.Base(actualPath), stat.ModTime(), f)
}

func (s *Server) studyAssistant() *study.Assistant {
	return study.NewAssistant(s.deps.Repo, s.deps.DeepSeek)
}

func (s *Server) handlePreclassPrep(w http.ResponseWriter, r *http.Request) {
	courseID := r.PathValue("courseId")
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var body struct {
		DocumentID string `json:"document_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.DocumentID) == "" {
		writeError(w, http.StatusBadRequest, "missing_document_id", "请先上传并选择要预习的课件。")
		return
	}
	dsKey, _ := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	res, err := s.studyAssistant().GeneratePreclassPrep(r.Context(), courseID, strings.TrimSpace(body.DocumentID), dsKey)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGroundedQA(w http.ResponseWriter, r *http.Request) {
	courseID := r.PathValue("courseId")
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var body struct {
		Question string `json:"question"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Question) == "" {
		writeError(w, http.StatusBadRequest, "missing_question", "请输入你想检索和提问的课程问题。")
		return
	}
	dsKey, _ := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	res, err := s.studyAssistant().AnswerGroundedQuestion(r.Context(), courseID, body.Question, dsKey)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDraftEmail(w http.ResponseWriter, r *http.Request) {
	courseID := r.PathValue("courseId")
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var body struct {
		LectureID   string `json:"lecture_id"`
		Mode        string `json:"mode"` // email | office_hour
		StudentName string `json:"student_name"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	dsKey, _ := s.deps.Vault.Get(secrets.ProviderDeepSeek)
	res, err := s.studyAssistant().DraftProfessorEmail(r.Context(), courseID, body.LectureID, body.Mode, body.StudentName, dsKey)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleExportCheatSheet(w http.ResponseWriter, r *http.Request) {
	md, err := s.studyAssistant().BuildCheatSheet(r.Context(), r.PathValue("courseId"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"markdown": md})
}

func (s *Server) handleExportAnki(w http.ResponseWriter, r *http.Request) {
	csvText, err := s.studyAssistant().BuildAnkiCSV(r.Context(), r.PathValue("courseId"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="lecturelens-anki.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(csvText))
}
