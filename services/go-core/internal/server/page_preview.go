package server

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func (s *Server) registerPagePreviews() {
	const path = "GET /api/v1/documents/{docId}/pages/{pageNo}/"
	for _, part := range []string{"preview", "render", "thumbnail", "images/{imageNo}"} {
		s.mux.HandleFunc(path+part, s.requireAuth(s.pagePreview))
	}
}
func (s *Server) pagePreview(w http.ResponseWriter, r *http.Request) {
	doc, err := s.deps.Repo.GetDocument(r.Context(), r.PathValue("docId"))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	n, err := strconv.Atoi(r.PathValue("pageNo"))
	file := s.reusableDocumentFile(doc)
	info, statErr := os.Lstat(file)
	hash, hashErr := hex.DecodeString(doc.SHA256)
	if err != nil || n < max(1, doc.PageFrom) || n >= max(1, doc.PageFrom)+doc.PageCount || statErr != nil || !info.Mode().IsRegular() || hashErr != nil || len(hash) != 32 {
		http.NotFound(w, r)
		return
	}
	base := fmt.Sprintf("/api/v1/documents/%s/pages/%d/", url.PathEscape(doc.ID), n)
	pdf := strings.EqualFold(filepath.Ext(file), ".pdf")
	metadata := strings.HasSuffix(r.URL.Path, "/preview")
	body := map[string]any{"file_path": file, "page_no": n}
	w.Header().Set("Cache-Control", "private, no-store")
	if pdf && metadata {
		writeJSON(w, 200, map[string]any{"render_kind": "pdf_image", "page_no": n, "image_url": base + "render", "thumbnail_url": base + "thumbnail"})
		return
	}
	if !metadata {
		if pdf != (r.PathValue("imageNo") == "") {
			http.NotFound(w, r)
			return
		}
		if !pdf {
			num, err := strconv.Atoi(r.PathValue("imageNo"))
			if err != nil || num < 1 {
				http.NotFound(w, r)
				return
			}
			body["image_no"] = num
		}
	}
	dir := filepath.Join(s.deps.DataDir, "cache", "page-renders")
	name := fmt.Sprintf("%s_p%d.png", doc.SHA256, n)
	if strings.HasSuffix(r.URL.Path, "/thumbnail") {
		if !pdf {
			http.NotFound(w, r)
			return
		}
		body["thumbnail"] = true
		name = fmt.Sprintf("%s_p%d_thumb.png", doc.SHA256, n)
	}
	serve := func(data []byte) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(data)
	}
	magic := []byte("\x89PNG\r\n\x1a\n")
	if pdf {
		cache := filepath.Join(dir, name)
		if f, err := os.Lstat(cache); err == nil && f.Mode().IsRegular() && f.Size() <= 5<<20 {
			if data, err := os.ReadFile(cache); err == nil && bytes.HasPrefix(data, magic) {
				serve(data)
				return
			}
		}
	}
	var result struct {
		PNG              []byte
		Title, Notes     string
		Formulas, Charts []string
		SmartArt         []string `json:"smart_art"`
		Missing          []string `json:"missing_reasons"`
		Bullets          []struct {
			Level int    `json:"level"`
			Text  string `json:"text"`
		}
		Tables [][][]string
		Count  int `json:"image_count"`
	}
	caller := s.documentWorker()
	if caller == nil || caller.PostJSONWithHeaders(r.Context(), "/v1/documents/preview", body, nil, &result) != nil {
		writeError(w, 503, "preview_unavailable", "暂时无法生成页面预览。")
		return
	}
	if metadata {
		images := []string{}
		for i := 1; i <= min(1000, result.Count); i++ {
			images = append(images, base+"images/"+strconv.Itoa(i))
		}
		writeJSON(w, 200, map[string]any{"render_kind": "pptx_structured", "page_no": n, "title": result.Title, "bullets": result.Bullets, "notes": result.Notes, "tables": result.Tables, "images": images, "image_urls": images,
			"formulas": result.Formulas, "charts": result.Charts, "smart_art": result.SmartArt, "missing_reasons": result.Missing})
		return
	}
	if !bytes.HasPrefix(result.PNG, magic) {
		http.NotFound(w, r)
		return
	}
	if pdf {
		_, _, _ = writeAtomicAudioFile(dir, name, result.PNG)
	}
	serve(result.PNG)
}
