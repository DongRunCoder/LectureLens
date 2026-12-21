package rag

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestDenseEvidenceUsesCurrentSourceAroundLateMatch(t *testing.T) {
	ctx := context.Background()
	engine, repository, courseID := embeddingTestCourse(t)
	prefix := strings.Repeat("Shared background for the course. ", 85)
	slideText := prefix + "\nAt equilibrium, λ = 0.4 describes the rate.\n"
	_, pages, err := repository.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: courseID, DocType: "slides", Title: "Case study.pdf", FilePath: "case-study.pdf", SHA256: "late-slide",
	}, []repo.DocumentPage{{PageNo: 7, RawText: slideText}})
	if err != nil {
		t.Fatal(err)
	}
	lecture, err := repository.CreateLecture(ctx, courseID, "Discussion", "live")
	if err != nil {
		t.Fatal(err)
	}
	transcript, err := repository.InsertTranscriptSegments(ctx, lecture.ID, []repo.TranscriptSegment{
		{StartMS: 72_000, EndMS: 100_000, RawText: prefix + "\nThe second example confirms λ = 0.9.\n"},
	})
	if err != nil {
		t.Fatal(err)
	}
	const model = "precomputed-fixture"
	err = engine.UpsertPrecomputedEmbedding(ctx, courseID, "slide", pages[0].ID, "", "Case study.pdf", slideText,
		model, []float32{1, 0}, 7, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	err = engine.UpsertPrecomputedEmbedding(ctx, courseID, "transcript", transcript[0].ID, "", "Discussion",
		transcript[0].RawText, model, []float32{0.8, 0.1}, 0, lecture.ID, 72_000)
	if err != nil {
		t.Fatal(err)
	}
	opts := SearchOptions{EmbeddingModel: model, QueryVector: []float32{1, 0}}
	const query = "λ"
	found := engine.courseVectorMatches(ctx, courseID, query, 2, opts)
	if len(found) != 2 {
		t.Fatalf("expected two vector candidates: %+v", found)
	}
	want := map[string]string{"slide": "λ = 0.4", "transcript": "λ = 0.9"}
	for _, item := range found {
		if !strings.Contains(item.hit.Snippet, want[item.hit.Kind]) || utf8.RuneCountInString(item.hit.Snippet) > 362 {
			t.Fatalf("%s evidence missed the late match: %q", item.hit.Kind, item.hit.Snippet)
		}
	}
	results, err := engine.HybridSearch(ctx, courseID, query, 2, opts)
	if err != nil || len(results.Hits) != 2 || results.Mode != "hybrid_rrf" {
		t.Fatalf("expected mixed vector and lexical results: %+v, %v", results, err)
	}
	for _, hit := range results.Hits {
		if !strings.Contains(hit.Snippet, want[hit.Kind]) || hit.Citation == "" || hit.FTSRank == 0 || hit.VectorScore == 0 {
			t.Fatalf("fusion lost content or location from an indexed source: %+v", hit)
		}
	}
}

func TestBilingualAliasesDoNotMultiplyRankCredit(t *testing.T) {
	ctx := context.Background()
	engine, repository, courseID := embeddingTestCourse(t)
	addEmbeddingPages(t, repository, courseID, "relevance model and relevance score", 1)
	if _, err := repository.UpsertGlossaryTerm(ctx, courseID, "relevance model", "检索主题", ""); err != nil {
		t.Fatal(err)
	}
	before, err := engine.HybridSearch(ctx, courseID, "检索主题", 5, SearchOptions{LocalOnly: true})
	if err != nil || len(before.Hits) != 1 || len(before.ExpandedQueries) != 1 {
		t.Fatalf("expected first glossary path to retrieve the page: %+v, %v", before, err)
	}
	if _, err := repository.UpsertGlossaryTerm(ctx, courseID, "relevance score", "检索主题", ""); err != nil {
		t.Fatal(err)
	}
	after, err := engine.HybridSearch(ctx, courseID, "检索主题", 5, SearchOptions{LocalOnly: true})
	if err != nil || len(after.Hits) != 1 || len(after.ExpandedQueries) != 2 ||
		after.Hits[0].SourceID != before.Hits[0].SourceID || after.Hits[0].RRFScore != before.Hits[0].RRFScore {
		t.Fatalf("synonymous expansions amplified the same candidate: before=%+v, after=%+v, %v", before, after, err)
	}
}

func TestExactFormulaRanksBeforeVectorOnlyCandidate(t *testing.T) {
	ctx := context.Background()
	engine, repository, courseID := embeddingTestCourse(t)
	_, pages, err := repository.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: courseID, DocType: "slides", Title: "Formula notes", FilePath: "formula.pdf", SHA256: "formula-notes",
	}, []repo.DocumentPage{
		{PageNo: 1, RawText: "Course schedule and administrative notes."},
		{PageNo: 2, RawText: "The operator ∇ identifies the gradient."},
	})
	if err != nil {
		t.Fatal(err)
	}
	const model = "partial-index"
	if err := engine.UpsertPrecomputedEmbedding(ctx, courseID, "slide", pages[0].ID, "", "Formula notes", pages[0].RawText,
		model, []float32{1, 0}, 1, "", 0); err != nil {
		t.Fatal(err)
	}
	result, err := engine.HybridSearch(ctx, courseID, "∇", 1, SearchOptions{EmbeddingModel: model, QueryVector: []float32{1, 0}})
	if err != nil || len(result.Hits) != 1 || result.Hits[0].SourceID != pages[1].ID {
		t.Fatalf("the exact formula was buried by an unrelated indexed page: %+v, %v", result, err)
	}
}

func TestTeachingSearchFiltersAssessmentFromLexicalAndVectorCandidates(t *testing.T) {
	ctx := context.Background()
	engine, repository, courseID := embeddingTestCourse(t)
	const model = "assessment-policy"
	for _, docType := range []string{"study_guide", "past_exam"} {
		_, pages, err := repository.CreateDocumentWithPages(ctx, repo.Document{
			CourseID: courseID, DocType: docType, Title: docType, FilePath: docType + ".pdf", SHA256: docType,
		}, []repo.DocumentPage{{PageNo: 1, RawText: "coefficient definition"}})
		if err != nil {
			t.Fatal(err)
		}
		if err := engine.UpsertPrecomputedEmbedding(ctx, courseID, "slide", pages[0].ID, "", docType, pages[0].RawText,
			model, []float32{1, 0}, 1, "", 0); err != nil {
			t.Fatal(err)
		}
	}
	opts := SearchOptions{EmbeddingModel: model, QueryVector: []float32{1, 0}, TeachingOnly: true}
	teaching, err := engine.HybridSearch(ctx, courseID, "coefficient", 5, opts)
	if err != nil || len(teaching.Hits) != 1 || teaching.Mode != "hybrid_rrf" ||
		teaching.Hits[0].DocType != "study_guide" || teaching.Hits[0].VectorScore == 0 {
		t.Fatalf("teaching evidence must keep the indexed guide only: %+v, %v", teaching, err)
	}
	opts.TeachingOnly = false
	catalog, err := engine.HybridSearch(ctx, courseID, "coefficient", 5, opts)
	if err != nil || len(catalog.Hits) != 2 {
		t.Fatalf("the full catalog must still return the exam: %+v, %v", catalog, err)
	}
	for _, hit := range catalog.Hits {
		if hit.DocType == "past_exam" {
			if hit.VectorScore == 0 || !strings.HasPrefix(hit.Citation, "[Past Exam ") {
				t.Fatalf("past exam lost its vector or document type: %+v", hit)
			}
			return
		}
	}
	t.Fatal("past exam missing from the full catalog")
}
