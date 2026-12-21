package rag

import (
	"context"
	"database/sql"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestLongPageTailIsRetrievedBySemantics(t *testing.T) {
	ctx := context.Background()
	engine, repository, courseID := embeddingTestCourse(t)
	const query = "household robot returns to its charger"
	const semanticOnly = "domestic robot returns to its charger"
	const evidence = "自主清洁设备在电量耗尽前回到补能基座。"
	const model = "BAAI/bge-large-zh-v1.5"
	prefix := "Household course newsletter\n" + strings.Repeat("学期安排与平时作业提交时间。\n", 140)
	doc, pages, err := repository.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: courseID, DocType: "slides", Title: "Week 12", FilePath: "long.pdf", SHA256: "long-page-fixture",
	}, []repo.DocumentPage{{PageNo: 1, RawText: prefix + strings.Repeat(evidence, 24)}, {PageNo: 2, RawText: "线性代数与幂级数。"}})
	if err != nil {
		t.Fatal(err)
	}
	other, err := repository.CreateCourse(ctx, "OTHER", "Other course", "")
	if err != nil {
		t.Fatal(err)
	}
	addEmbeddingPages(t, repository, other.ID, evidence, 1)
	var tailInputs atomic.Int32
	endpoint := embeddingTestServer(t, func(inputs []string) [][]float32 {
		vectors := make([][]float32, len(inputs))
		for i, input := range inputs {
			if utf8.RuneCountInString(input) > maxEmbeddingRunesForModel(model) {
				t.Errorf("embedding input exceeds the model limit")
			}
			switch {
			case input == query || input == semanticOnly:
				vectors[i] = []float32{1, 0}
			case strings.Contains(input, evidence):
				tailInputs.Add(1)
				vectors[i] = []float32{1, 0}
			case strings.Contains(input, "线性代数"):
				vectors[i] = []float32{0.55, 0.83}
			default:
				vectors[i] = []float32{0, 1}
			}
		}
		return vectors
	})
	index := func(id string) IndexReport {
		t.Helper()
		report, err := engine.IndexCourse(ctx, id, "test", endpoint.URL, model)
		if err != nil || report.DegradedReason != "" {
			t.Fatalf("index course: %+v, %v", report, err)
		}
		return report
	}
	if rep := index(courseID); rep.EmbeddedNew != 2 || rep.TotalItems != 2 {
		t.Fatalf("index must report source pages, got %+v", rep)
	}
	if tailInputs.Load() < 2 {
		t.Error("expected multiple highly relevant passages from the same page")
	}
	index(other.ID)
	if report := index(courseID); report.EmbeddedNew != 0 || report.SkippedCached != 2 {
		t.Fatalf("complete index must be reusable: %+v", report)
	}
	opts := SearchOptions{EmbeddingKey: "test", EmbeddingBaseURL: endpoint.URL, EmbeddingModel: model}
	result, err := engine.HybridSearch(ctx, courseID, semanticOnly, 5, opts)
	if err != nil || len(result.Hits) != 2 || result.Mode != "hybrid_rrf" || result.Hits[0].SourceID != pages[0].ID ||
		result.Hits[0].FTSRank != 0 || result.Hits[0].VectorScore < 0.99 || result.Hits[0].Citation != "[Slide 1 · Week 12]" ||
		!strings.Contains(result.Hits[0].Snippet, evidence) || result.Hits[1].SourceID != pages[1].ID {
		t.Fatalf("expected two distinct pages with tail evidence first via vectors only: %+v, %v", result, err)
	}
	result, err = engine.HybridSearch(ctx, courseID, query, 5, opts)
	if err != nil || len(result.Hits) != 2 || result.Hits[0].FTSRank == 0 || !strings.Contains(result.Hits[0].Snippet, evidence) {
		t.Fatalf("incidental prefix keyword discarded the matched passage: %+v, %v", result, err)
	}
	if err := repository.DeleteDocument(ctx, doc.ID); err != nil {
		t.Fatal(err)
	}
	result, err = engine.HybridSearch(ctx, courseID, query, 5, opts)
	if err != nil || len(result.Hits) != 0 {
		t.Fatalf("deleted or foreign material was retrieved: %+v, %v", result, err)
	}
}

func TestLegacyPrefixIndexRebuildAndPassageLifecycle(t *testing.T) {
	ctx := context.Background()
	engine, repository, courseID := embeddingTestCourse(t)
	text := strings.Repeat("long slide text without token cutoffs. ", 120)
	doc, pages, err := repository.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: courseID, DocType: "slides", Title: "Legacy pages", FilePath: "legacy.pdf", SHA256: "legacy-passage-fixture",
	}, []repo.DocumentPage{{PageNo: 1, RawText: text}, {PageNo: 2, RawText: "Short page."}})
	if err != nil {
		t.Fatal(err)
	}
	const model = "same-model"
	var fail atomic.Bool
	var calls atomic.Int32
	server := embeddingTestServer(t, func(inputs []string) [][]float32 {
		if calls.Add(1) == 2 && fail.Load() {
			return nil
		}
		return repeatEmbedding(len(inputs), []float32{1, 0})
	})
	space := (EmbeddingRouteTarget{BaseURL: server.URL, Model: model}).spaceKey()
	if err := engine.store.WriteTx(ctx, func(tx *sql.Tx) error {
		for _, page := range pages {
			candidate := indexCandidate{SourceType: "slide", SourceID: page.ID, Title: doc.Title,
				Text: page.RawText, Hash: contentHash(page.RawText), PageNo: page.PageNo}
			if err := saveEmbedding(ctx, tx, candidate, courseID, model, space, "legacy", []float32{1, 0}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	coverage := func(want int) {
		t.Helper()
		got, err := engine.CourseIndexCoverage(ctx, courseID, "key", server.URL, model)
		if err != nil || got.IndexedItems != want || got.TotalItems != 2 {
			t.Fatalf("unexpected full-source coverage: %+v, %v", got, err)
		}
	}
	children := func() int {
		t.Helper()
		var count int
		if err := engine.store.DB().QueryRow(`SELECT count(*) FROM knowledge_embedding_passages`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	coverage(1)
	fail.Store(true)
	report, err := engine.RebuildCourseIndex(ctx, courseID, "key", server.URL, model)
	if err != nil || report.EmbeddedNew != 0 || report.DegradedReason == "" || children() != 0 {
		t.Fatalf("partial passage batch was published: %+v, %v", report, err)
	}
	coverage(1)
	fail.Store(false)
	report, err = engine.RebuildCourseIndex(ctx, courseID, "key", server.URL, model)
	if err != nil || report.EmbeddedNew != 2 || report.SkippedCached != 0 || report.ResumedPassages != 12 || children() < 12 {
		t.Fatalf("legacy prefix was not replaced with the full resumed generation: %+v, %v", report, err)
	}
	coverage(2)
	if _, err := engine.store.DB().Exec(`UPDATE document_pages SET raw_text = 'Edited long page.' WHERE id = ?`, pages[0].ID); err != nil {
		t.Fatal(err)
	}
	if children() != 0 || countEmbeddings(t, engine, courseID) != 1 {
		t.Fatal("editing a page must invalidate all its cached passages")
	}
	coverage(1)
}

func TestFullyIndexedBackupWinsOverLegacyPrefixAtEqualSourceCount(t *testing.T) {
	ctx := context.Background()
	engine, repository, courseID := embeddingTestCourse(t)
	const text = "蜿蜒的小径为乘客规划路线。"
	doc, pages, err := repository.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: courseID, DocType: "slides", Title: "Transport", FilePath: "transport.pdf", SHA256: "layout-failover",
	}, []repo.DocumentPage{{PageNo: 1, RawText: strings.Repeat(text, 50)}})
	if err != nil {
		t.Fatal(err)
	}
	const model = "same-model"
	var primaryCalls atomic.Int32
	primary := embeddingTestServer(t, func(inputs []string) [][]float32 {
		primaryCalls.Add(1)
		return repeatEmbedding(len(inputs), []float32{1, 0})
	})
	backup := embeddingTestServer(t, func(inputs []string) [][]float32 {
		return repeatEmbedding(len(inputs), []float32{0, 1})
	})
	legacy := indexCandidate{SourceType: "slide", SourceID: pages[0].ID, Title: doc.Title,
		Text: pages[0].RawText, Hash: contentHash(pages[0].RawText), PageNo: 1}
	if err := engine.store.WriteTx(ctx, func(tx *sql.Tx) error {
		space := (EmbeddingRouteTarget{BaseURL: primary.URL, Model: model}).spaceKey()
		return saveEmbedding(ctx, tx, legacy, courseID, model, space, "legacy", []float32{1, 0})
	}); err != nil {
		t.Fatal(err)
	}
	if report, err := engine.IndexCourse(ctx, courseID, "backup", backup.URL, model); err != nil || report.EmbeddedNew != 1 {
		t.Fatalf("backup index: %+v, %v", report, err)
	}
	engine.SetEmbeddingChainResolver(func() []EmbeddingRouteTarget {
		return []EmbeddingRouteTarget{{APIKey: "backup", BaseURL: backup.URL, Model: model}}
	})
	result, err := engine.HybridSearch(ctx, courseID, "traveller navigation", 5,
		SearchOptions{EmbeddingKey: "primary", EmbeddingBaseURL: primary.URL, EmbeddingModel: model})
	if err != nil || len(result.Hits) != 1 || result.Mode != "hybrid_rrf" || primaryCalls.Load() != 0 {
		t.Fatalf("prefix-only primary hid the fully indexed backup: %+v, %v, primary calls=%d", result, err, primaryCalls.Load())
	}
}

func TestTailPassageEvidenceKeepsThePrecedingSentence(t *testing.T) {
	ctx := context.Background()
	engine, repository, courseID := embeddingTestCourse(t)
	const lead = "Emergency triage treats severely injured patients first."
	const tail = " A priority queue allocates service by severity rather than time of entry."
	const query = "Urgent arrivals bypass long queues?"
	prefix := strings.Repeat("星", 3*(embeddingPassageRunes-embeddingOverlap)-len(lead)-1)
	_, _, err := repository.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: courseID, DocType: "slides", Title: "Triage model", FilePath: "triage.pdf", SHA256: "boundary-fixture",
	}, []repo.DocumentPage{{PageNo: 1, RawText: prefix + "\n" + lead + tail}})
	if err != nil {
		t.Fatal(err)
	}
	server := embeddingTestServer(t, func(inputs []string) [][]float32 {
		var out [][]float32
		for _, input := range inputs {
			if input == query || strings.Contains(input, strings.TrimSpace(tail)) {
				out = append(out, []float32{1, 0})
			} else {
				out = append(out, []float32{0, 1})
			}
		}
		return out
	})
	if report, err := engine.IndexCourse(ctx, courseID, "test", server.URL, "model"); err != nil || report.EmbeddedNew != 1 {
		t.Fatalf("index: %+v, %v", report, err)
	}
	result, err := engine.HybridSearch(ctx, courseID, query, 5, SearchOptions{EmbeddingKey: "test", EmbeddingBaseURL: server.URL, EmbeddingModel: "model"})
	if err != nil || len(result.Hits) != 1 || result.Hits[0].FTSRank != 0 || !strings.Contains(result.Hits[0].Snippet, lead+tail) {
		t.Fatalf("winning tail omitted the source sentence immediately before it: %+v, %v", result, err)
	}
}
