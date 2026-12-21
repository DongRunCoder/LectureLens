package server

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/dongruncoder/lecture-lens/go-core/internal/study"
)

type stubOCRWorker struct{}

func (s *stubOCRWorker) PostJSONWithHeaders(_ context.Context, _ string, _ any, _ map[string]string, out any) error {
	raw, _ := json.Marshal(map[string]any{
		"ocr_markdown": "$$\\det(A - \\lambda I) = 0$$",
		"parse_source": "vision_api",
		"usage":        map[string]any{"provider": "qwen", "model": "qwen-vl-plus", "prompt_tokens": 310, "completion_tokens": 40},
	})
	return json.Unmarshal(raw, out)
}

func TestPhase3SnapshotsPreclassFTS5QAEmailAndExports(t *testing.T) {
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "study.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	r := repo.New(store)
	api := New(Dependencies{
		Store:     store,
		Repo:      r,
		DocWorker: &stubOCRWorker{},
		Vault:     secrets.NewVault(),
		DataDir:   tmp,
		Token:     "tok-study",
	})
	ts := httptest.NewServer(api.Handler())
	defer ts.Close()

	doReq := func(method, path string, body []byte, contentType string) *http.Response {
		req, _ := http.NewRequest(method, ts.URL+path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer tok-study")
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		return resp
	}

	ctx := context.Background()
	course, _ := r.CreateCourse(ctx, "MATH 210", "Linear Algebra", "2026 Fall")
	lec, _ := r.CreateLecture(ctx, course.ID, "Week 7 Characteristic Polynomial", "live")
	_, _ = r.InsertTranscriptSegments(ctx, lec.ID, []repo.TranscriptSegment{
		{StartMS: 90000, EndMS: 95000, RawText: "Characteristic polynomial det(A - lambda I) finds all eigenvalues."},
	})
	_, _ = r.CreateBookmark(ctx, lec.ID, "confused", 92000, "Characteristic polynomial root multiplicity")
	doc, _, _ := r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, LectureID: lec.ID, DocType: "slides", Title: "Week7.pdf", FilePath: "w7.pdf", SHA256: "abc",
	}, []repo.DocumentPage{
		{PageNo: 1, RawText: "Characteristic Polynomial and Eigenvalues", Keywords: []string{"Characteristic", "Eigenvalues"}},
	})

	// 1. Blackboard snapshot PNG upload + OCR + Qwen Vision usage logging.
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	_ = mw.WriteField("timestamp_ms", "92000")
	fw, _ := mw.CreateFormFile("image", "board.png")
	var original bytes.Buffer
	if err := png.Encode(&original, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(original.Bytes())
	_ = mw.Close()

	snapResp := doReq(http.MethodPost, "/api/v1/lectures/"+lec.ID+"/snapshots", mp.Bytes(), mw.FormDataContentType())
	var snap repo.Snapshot
	_ = json.NewDecoder(snapResp.Body).Decode(&snap)
	snapResp.Body.Close()
	if snapResp.StatusCode != http.StatusCreated || !strings.Contains(snap.OCRMarkdown, "\\lambda") {
		t.Fatalf("snapshot upload failed: status=%d snap=%+v", snapResp.StatusCode, snap)
	}
	path := "/api/v1/lectures/" + lec.ID + "/snapshots/" + snap.ID + "/image"
	imgResp := doReq(http.MethodGet, path, nil, "")
	imageBytes, imgErr := io.ReadAll(imgResp.Body)
	imgResp.Body.Close()
	if imgErr != nil || imgResp.StatusCode != http.StatusOK || imgResp.Header.Get("Content-Type") != "image/png" ||
		!bytes.Equal(imageBytes, original.Bytes()) {
		t.Fatalf("original snapshot not replayable: %d, %v", imgResp.StatusCode, imgErr)
	}
	unauth, err := http.Get(ts.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("snapshot image without Core token returned %d", unauth.StatusCode)
	}

	// 2. Pre-class 3-min prep injects glossary terms.
	prepResp := doReq(http.MethodPost, "/api/v1/courses/"+course.ID+"/preclass-prep", []byte(`{"document_id":"`+doc.ID+`"}`), "application/json")
	var prep study.PreclassPrepResult
	_ = json.NewDecoder(prepResp.Body).Decode(&prep)
	prepResp.Body.Close()
	if prepResp.StatusCode != http.StatusOK || len(prep.InjectedTerms) == 0 {
		t.Fatalf("preclass prep failed: status=%d prep=%+v", prepResp.StatusCode, prep)
	}

	// 3. FTS5 Grounded Q&A retrieves both slide & transcript citations.
	qaResp := doReq(http.MethodPost, "/api/v1/courses/"+course.ID+"/qa", []byte(`{"question":"What is Characteristic Polynomial?"}`), "application/json")
	var qa study.GroundedQAResult
	_ = json.NewDecoder(qaResp.Body).Decode(&qa)
	qaResp.Body.Close()
	if qaResp.StatusCode != http.StatusOK || len(qa.Citations) < 2 {
		t.Fatalf("expected slide + transcript FTS5 citations, got status=%d qa=%+v", qaResp.StatusCode, qa)
	}

	// 4. Draft polite English professor email from unresolved ❓ bookmarks.
	mailResp := doReq(http.MethodPost, "/api/v1/courses/"+course.ID+"/email-draft", []byte(`{"mode":"email","student_name":"Alex"}`), "application/json")
	var mail study.EmailDraftResult
	_ = json.NewDecoder(mailResp.Body).Decode(&mail)
	mailResp.Body.Close()
	if mailResp.StatusCode != http.StatusOK || !strings.Contains(mail.BodyEn, "Dear Professor") || mail.SourceCnt != 1 {
		t.Fatalf("email draft failed: status=%d mail=%+v", mailResp.StatusCode, mail)
	}

	// 5. Cheat Sheet & Anki CSV exports.
	for _, topic := range []string{"Due fixture topic", "Fresh fixture topic"} {
		if _, err := r.UpdateTopicManualOverride(ctx, course.ID, topic, "force_mastered"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.DB().ExecContext(ctx, `UPDATE topic_mastery SET next_review_at = '2000-01-01T00:00:00Z' WHERE course_id = ? AND topic = 'Due fixture topic'`, course.ID); err != nil {
		t.Fatal(err)
	}
	csResp := doReq(http.MethodGet, "/api/v1/courses/"+course.ID+"/export/cheatsheet", nil, "")
	var cs map[string]string
	_ = json.NewDecoder(csResp.Body).Decode(&cs)
	csResp.Body.Close()
	if csResp.StatusCode != http.StatusOK || !strings.Contains(cs["markdown"], "MATH 210") {
		t.Fatalf("cheatsheet export failed: %d %+v", csResp.StatusCode, cs)
	}
	if !strings.Contains(cs["markdown"], "Due fixture topic") || !strings.Contains(cs["markdown"], "已到复习时间") || strings.Contains(cs["markdown"], "Fresh fixture topic") {
		t.Fatalf("cheatsheet did not distinguish due and fresh mastery: %s", cs["markdown"])
	}

	ankiResp := doReq(http.MethodGet, "/api/v1/courses/"+course.ID+"/export/anki.csv", nil, "")
	csvBytes, _ := io.ReadAll(ankiResp.Body)
	ankiResp.Body.Close()
	if ankiResp.StatusCode != http.StatusOK || !strings.HasPrefix(string(csvBytes), "Front,Back,Tags") {
		t.Fatalf("anki export failed: %d %s", ankiResp.StatusCode, string(csvBytes))
	}
	csv := string(csvBytes)
	if !strings.Contains(csv, "Due fixture topic") || !strings.Contains(csv, "exam_due") || strings.Contains(csv, "Fresh fixture topic") {
		t.Fatalf("anki did not distinguish due and fresh mastery: %s", csv)
	}
}
