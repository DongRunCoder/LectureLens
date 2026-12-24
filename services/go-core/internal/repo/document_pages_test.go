package repo

import (
	"errors"
	"testing"
	"time"
)

func TestDocumentReplacementRangeAndLeases(t *testing.T) {
	ctx := t.Context()
	r := openTestRepo(t)
	course, err := r.CreateCourse(ctx, "C", "Class", "")
	if err != nil {
		t.Fatal(err)
	}
	doc := Document{CourseID: course.ID, Title: "first", DocType: "slides", SHA256: "old", FilePath: "example.pdf"}
	old, _, err := r.CreateUploadedDocument(ctx, doc, []DocumentPage{{PageNo: 1, RawText: "old"}})
	if err != nil {
		t.Fatal(err)
	}
	doc.SHA256 = "next"
	doc.ReplaceDocumentID = old.ID
	doc.PageFrom = 4
	doc.PageTo = 6
	next, _, err := r.CreateUploadedDocument(ctx, doc, nil)
	if err != nil || next.IsActive || next.Revision != 2 {
		t.Fatal(next, err)
	}
	job, _, _ := r.FindLatestJob(ctx, DocumentProcessingJob, next.ID)
	if n, err := r.NextDocumentBasePage(ctx, next.ID); n != 4 || err != nil {
		t.Fatal(n, err)
	}
	if err := r.SaveDocumentBase(ctx, job, []DocumentPage{{PageNo: 6, NeedsVision: true}, {PageNo: 4, NeedsVision: true}, {PageNo: 5, RawText: "text"}}, 3, nil); err != nil {
		t.Fatal(err)
	}
	job, _, _ = r.FindLatestJob(ctx, DocumentProcessingJob, next.ID)
	if active, err := r.ListDocuments(ctx, course.ID, "", ""); err != nil || len(active) != 1 || active[0].ID != old.ID {
		t.Fatal(active, err)
	}
	p1, ok, err := r.ClaimOCRPage(ctx, job, time.Minute)
	if !ok || err != nil || p1.PageNo != 4 {
		t.Fatal(p1, err)
	}
	p2, ok, err := r.ClaimOCRPage(ctx, job, time.Minute)
	if !ok || err != nil || p2.PageNo != 6 {
		t.Fatal(p2, err)
	}
	p2.EnhancedMarkdown = "six"
	if err = r.SaveDocumentOCRPage(ctx, job, p2, `{"after":6}`, nil); err != nil {
		t.Fatal(err)
	}
	if err = r.SaveDocumentOCRPage(ctx, job, p2, "{}", nil); !errors.Is(err, ErrResultInputsChanged) {
		t.Fatal("late write", err)
	}
	if err = r.ReleaseOCRPage(ctx, p1); err != nil {
		t.Fatal(err)
	}
	job, _, _ = r.FindLatestJob(ctx, DocumentProcessingJob, next.ID)
	retry, ok, err := r.ClaimOCRPage(ctx, job, time.Minute)
	if !ok || err != nil || retry.PageNo != 4 {
		t.Fatal("missed gap", retry, err)
	}
	p1.EnhancedMarkdown = "late"
	if err = r.SaveDocumentOCRPage(ctx, job, p1, "{}", nil); !errors.Is(err, ErrResultInputsChanged) {
		t.Fatal("stale lease", err)
	}
	retry.EnhancedMarkdown = "four"
	if err = r.SaveDocumentOCRPage(ctx, job, retry, "{}", nil); err != nil {
		t.Fatal(err)
	}
	current, _ := r.GetDocument(ctx, next.ID)
	prior, _ := r.GetDocument(ctx, old.ID)
	if !current.IsActive || prior.IsActive || current.ParseStatus != "ready" || current.PageCount != 3 {
		t.Fatal(current, prior)
	}
	if pages, err := r.ListDocumentPages(ctx, old.ID); err != nil || len(pages) != 1 || pages[0].RawText != "old" {
		t.Fatal(pages, err)
	}
}
func TestFailedReplacementPreservesOld(t *testing.T) {
	r := openTestRepo(t)
	ctx := t.Context()
	c, _ := r.CreateCourse(ctx, "C", "Class", "")
	doc := Document{CourseID: c.ID, Title: "old", DocType: "slides", FilePath: "test.pdf"}
	old, _, _ := r.CreateUploadedDocument(ctx, doc, []DocumentPage{{PageNo: 1, RawText: "original"}})
	doc.ReplaceDocumentID = old.ID
	failed, _, err := r.CreateUploadedDocument(ctx, doc, nil)
	if err != nil {
		t.Fatal(err)
	}
	j, _, _ := r.FindLatestJob(ctx, DocumentProcessingJob, failed.ID)
	if err = r.FinishDocumentProcessing(ctx, j, "failed", "invalid"); err != nil {
		t.Fatal(err)
	}
	visible, _ := r.ListDocuments(ctx, c.ID, "", "")
	if len(visible) != 1 || visible[0].ID != old.ID {
		t.Fatal(visible)
	}
}
