package repo

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
)

func TestKnowledgeSearchRanksMixedSourcesAndLanguages(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "search.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := New(store)
	course, err := r.CreateCourse(ctx, "RAG101", "Evidence ranking", "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := r.CreateCourse(ctx, "RAG102", "Other course", "")
	if err != nil {
		t.Fatal(err)
	}
	var slides []DocumentPage
	for i := 1; i <= 40; i++ {
		slides = append(slides, DocumentPage{PageNo: i, RawText: "Weekly review and administrative notes. 实验安排：请先阅读规定。"})
	}
	slides = append(slides, DocumentPage{PageNo: 41, RawText: "Kosaraju finds strongly connected components."})
	_, pages, err := r.CreateDocumentWithPages(ctx, Document{
		CourseID: course.ID, DocType: "slides", Title: "Weekly slides", FilePath: "slides.pdf", SHA256: "fixture-slides",
	}, slides)
	if err != nil {
		t.Fatal(err)
	}
	lecture, err := r.CreateLecture(ctx, course.ID, "State-space lecture", "live")
	if err != nil {
		t.Fatal(err)
	}
	segments, err := r.InsertTranscriptSegments(ctx, lecture.ID, []TranscriptSegment{{
		StartMS: 18000, EndMS: 21000, RawText: "In this review, the Riccati equation appears in Kalman filtering with Gaussian noise.",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = r.CreateDocumentWithPages(ctx, Document{
		CourseID: other.ID, DocType: "slides", Title: "Outside the course", FilePath: "other.pdf", SHA256: "other",
	}, []DocumentPage{{PageNo: 1, RawText: "Review Riccati Kalman Gaussian Kosaraju 实验安排"}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query, wantID, kind string
	}{
		{"review Riccati Kalman Gaussian", segments[0].ID, "transcript"},
		{"Kosaraju 实验安排", pages[40].ID, "slide"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			hits, err := r.SearchCourseKnowledge(ctx, course.ID, tc.query, 5)
			if err != nil || len(hits) != 5 || hits[0].SourceID != tc.wantID || hits[0].Kind != tc.kind {
				t.Fatalf("expected %s %s as first mixed hit, got %+v, error=%v", tc.kind, tc.wantID, hits, err)
			}
			foundOtherKind := false
			for _, hit := range hits {
				if strings.Contains(hit.Title, "Outside the course") {
					t.Fatalf("result escaped course boundary: %+v", hit)
				}
				foundOtherKind = foundOtherKind || hit.Kind != tc.kind
			}
			if tc.kind == "transcript" && !foundOtherKind {
				t.Fatalf("expected slides and transcripts in one result: %+v", hits)
			}
		})
	}
}

func TestKnowledgeSearchFindsFormulaSymbolsAndLateEvidence(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "search.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := New(store)
	course, err := r.CreateCourse(ctx, "MATH101", "Formula search", "")
	if err != nil {
		t.Fatal(err)
	}
	_, pages, err := r.CreateDocumentWithPages(ctx, Document{
		CourseID: course.ID, DocType: "slides", Title: "Formula notes", FilePath: "notes.pdf", SHA256: "fixture-notes",
	}, []DocumentPage{
		{PageNo: 1, RawText: "Eigenvalue definitions\n" + strings.Repeat("Background paragraph. ", 60) + "The characteristic equation has eigenvalue λ > 0."},
		{PageNo: 2, RawText: "Vector calculus\n" + strings.Repeat("背景文字。", 160) + "Divergence is ∇·F in this convention."},
		{PageNo: 3, RawText: "Probability is not itself the notation. Lowercase p is another notation."},
		{PageNo: 4, RawText: "Conditional probabilities\nP(A|B) is the conditional probability of A given B."},
		{PageNo: 5, RawText: "A gradient ∇ on scalar fields."},
		{PageNo: 6, RawText: "Regression coefficients", EnhancedMarkdown: `The slope is $\beta$.`},
		{PageNo: 7, RawText: "The quadratic term x² has an offset of y - z."},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query, excerpt string
		page           int
	}{
		{"λ", "λ > 0", 1},
		{"∇", "∇", 2},
		{"P", "P(A|B)", 4},
		{"∇·F", "∇·F", 2},
		{"∇ · F", "∇·F", 2},
		{"DIVERGENCE", "Divergence is ∇·F", 2},
		{"P(A|B)", "P(A|B)", 4},
		{"β", `\beta`, 6},
		{"−", "y - z", 7},
		{"x²", "x²", 7},
	} {
		t.Run(tc.query, func(t *testing.T) {
			hits, err := r.SearchCourseKnowledge(ctx, course.ID, tc.query, 5)
			if err != nil || len(hits) == 0 {
				t.Fatalf("no evidence for %q: %+v, error=%v", tc.query, hits, err)
			}
			found := false
			for i, hit := range hits {
				if tc.query == "P" && hit.SourceID == pages[2].ID {
					t.Fatalf("case-sensitive notation P matched a lowercase p: %+v", hit)
				}
				if hit.SourceID == pages[tc.page-1].ID && strings.Contains(hit.Snippet, tc.excerpt) && (tc.query == "∇" || i == 0) {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected page %d with matching excerpt %q, got %+v", tc.page, tc.excerpt, hits)
			}
		})
	}
}
