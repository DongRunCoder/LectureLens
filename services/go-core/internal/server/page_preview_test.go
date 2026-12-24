package server

import (
	"context"
	"encoding/json"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"net/http/httptest"
	"strings"
	"testing"
)

type pdfFixture struct{ calls int }

func (f *pdfFixture) PostJSONWithHeaders(_ context.Context, _ string, _ any, _ map[string]string, out any) error {
	f.calls++
	return json.Unmarshal([]byte(`{"png":"iVBORw0KGgo="}`), out)
}
func TestAuthenticatedPreviewAndCache(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	f := &pdfFixture{}
	s := New(Dependencies{Store: store, DataDir: t.TempDir(), Token: "test", DocWorker: f})
	course, _ := s.deps.Repo.CreateCourse(ctx, "A", "Title", "")
	doc := repo.Document{CourseID: course.ID, Title: "A", DocType: "slides", SHA256: strings.Repeat("a", 64), ParseStatus: "ready"}
	doc.FilePath, err = s.ensureDocumentOriginal(doc, "", ".pdf", []byte("example"))
	if err != nil {
		t.Fatal(err)
	}
	doc, _, err = s.deps.Repo.CreateDocumentWithPages(ctx, doc, []repo.DocumentPage{{PageNo: 1, RawText: "test"}})
	if err != nil {
		t.Fatal(err)
	}
	for i, path := range []string{"1/preview", "2/preview", "1/preview", "1/render", "1/render"} {
		req := httptest.NewRequest("GET", "/api/v1/documents/"+doc.ID+"/pages/"+path, nil)
		if i != 0 {
			req.Header.Set("Authorization", "Bearer test")
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, req)
		if w.Code != []int{401, 404, 200, 200, 200}[i] || i == 2 && !strings.Contains(w.Body.String(), "pdf_image") {
			t.Fatal(i, w.Code, w.Body.String())
		}
	}
	if f.calls != 1 {
		t.Fatal("cache miss", f.calls)
	}
}

func TestPreviewForwardsSlideContent(t *testing.T) {
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	f := documentWorkerFunc(func(ctx context.Context, path string, in any, h map[string]string, out any) error {
		return json.Unmarshal([]byte(`{"formulas":["x"],"charts":["y"],"smart_art":["z"],"missing_reasons":["unsupported_image"]}`), out)
	})
	api := New(Dependencies{Store: store, DataDir: t.TempDir(), Token: "test", DocWorker: f})
	c, _ := api.deps.Repo.CreateCourse(t.Context(), "slide", "Lecture", "")
	doc := repo.Document{CourseID: c.ID, DocType: "slides", SHA256: strings.Repeat("b", 64), ParseStatus: "ready", Title: "slide"}
	doc.FilePath, err = api.ensureDocumentOriginal(doc, "", ".pptx", []byte("example"))
	if err != nil {
		t.Fatal(err)
	}
	doc, _, err = api.deps.Repo.CreateDocumentWithPages(t.Context(), doc, []repo.DocumentPage{{PageNo: 1}})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/api/v1/documents/"+doc.ID+"/pages/1/preview", nil)
	req.Header.Set("Authorization", "Bearer test")
	rec := httptest.NewRecorder()
	api.Handler().ServeHTTP(rec, req)
	for _, field := range []string{"formulas", "charts", "smart_art", "missing_reasons", "image_urls"} {
		if !strings.Contains(rec.Body.String(), field) {
			t.Fatal(field, rec.Body)
		}
	}
}
