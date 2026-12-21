package rag

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func TestVectorSearchStillFindsValidPublishedSourceAfterOtherPagesChange(t *testing.T) {
	ctx := context.Background()
	engine, repository, courseID := embeddingTestCourse(t)
	_, pages, err := repository.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: courseID, DocType: "slides", Title: "Index validity fixture", SHA256: "mixed-sources",
	}, []repo.DocumentPage{
		{PageNo: 1, RawText: "First old page"},
		{PageNo: 2, RawText: "Second old page"},
		{PageNo: 3, RawText: "Third old page"},
		{PageNo: 4, RawText: "Durable unaffected passage"},
	})
	if err != nil {
		t.Fatal(err)
	}
	upstream := embeddingTestServer(t, func(inputs []string) [][]float32 {
		vectors := make([][]float32, len(inputs))
		for i, input := range inputs {
			vectors[i] = []float32{1, 0}
			if strings.Contains(input, "unaffected") {
				vectors[i] = []float32{0.96, 0.28}
			}
		}
		return vectors
	})
	report, err := engine.RebuildCourseIndex(ctx, courseID, "fixture", upstream.URL, "model")
	if err != nil || report.EmbeddedNew != len(pages) {
		t.Fatalf("rebuild: %+v %v", report, err)
	}
	if _, err := engine.store.DB().ExecContext(ctx, "UPDATE document_pages SET raw_text = ? WHERE id IN (?, ?, ?)", "A different current subject", pages[0].ID, pages[1].ID, pages[2].ID); err != nil {
		t.Fatal(err)
	}
	result, err := engine.HybridSearch(ctx, courseID, "xylophonic equilibrium", 1, SearchOptions{
		EmbeddingKey: "fixture", EmbeddingBaseURL: upstream.URL, EmbeddingModel: "model",
	})
	if err != nil || len(result.Hits) != 1 || result.Hits[0].SourceID != pages[3].ID || result.Hits[0].FTSRank != 0 {
		t.Fatalf("changed pages hid the still-current semantic hit: %+v %v", result, err)
	}
}

func TestEmbeddingRebuildDoesNotPublishLateResponsesAfterChange(t *testing.T) {
	for _, change := range []string{"source", "credentials"} {
		t.Run(change, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			engine, repository, courseID := embeddingTestCourse(t)
			document := addEmbeddingPages(t, repository, courseID, "Rebuild guard fixture", 1)
			arrived, release := make(chan struct{}), make(chan struct{})
			var started, finished sync.Once
			unblock := func() { finished.Do(func() { close(release) }) }
			defer unblock()
			upstream := embeddingTestServer(t, func(inputs []string) [][]float32 {
				started.Do(func() { close(arrived) })
				select {
				case <-release:
					return repeatEmbedding(len(inputs), []float32{1, 0})
				case <-ctx.Done():
					return nil
				}
			})
			vault := secrets.NewVault()
			vault.Set(secrets.ProviderEmbedding, "fixture")
			_, guard := vault.CaptureEmbeddingCredentials()
			type outcome struct {
				report IndexReport
				err    error
			}
			result := make(chan outcome, 1)
			go func() {
				report, err := engine.RebuildCourseIndexGuarded(ctx, courseID, "fixture", upstream.URL, "model", guard)
				result <- outcome{report: report, err: err}
			}()
			select {
			case <-arrived:
			case <-ctx.Done():
				t.Fatal("index request did not reach the local provider")
			}
			if change == "source" {
				if _, err := engine.store.DB().ExecContext(ctx, "UPDATE document_pages SET raw_text = ? WHERE document_id = ?", "Replacement evidence", document.ID); err != nil {
					t.Fatal(err)
				}
			} else {
				vault.Set(secrets.ProviderEmbedding, "")
				vault.Set(secrets.ProviderEmbedding, "fixture")
			}
			unblock()
			select {
			case got := <-result:
				if change == "credentials" && !errors.Is(got.err, secrets.ErrEmbeddingCredentialsChanged) ||
					change == "source" && (got.err != nil || got.report.DegradedReason == "") {
					t.Fatalf("obsolete rebuild result: %+v %v", got.report, got.err)
				}
			case <-ctx.Done():
				t.Fatal("obsolete rebuild did not return")
			}
			if published := countEmbeddings(t, engine, courseID); published != 0 {
				t.Fatalf("obsolete provider response wrote %d visible rows", published)
			}
			_, guard = vault.CaptureEmbeddingCredentials()
			report, err := engine.RebuildCourseIndexGuarded(ctx, courseID, "fixture", upstream.URL, "model", guard)
			if err != nil || report.EmbeddedNew != 1 {
				t.Fatalf("current rebuild failed: %+v %v", report, err)
			}
		})
	}
}

func TestVectorSearchRetriesWhenPublicationChangesDuringQueryEmbedding(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	engine, repository, courseID := embeddingTestCourse(t)
	addEmbeddingPages(t, repository, courseID, "Atomic publication fixture", 2)
	const query = "xylophonic equilibrium"
	var rotated atomic.Bool
	var queryCalls atomic.Int32
	arrived, release := make(chan struct{}), make(chan struct{})
	var done sync.Once
	unblock := func() { done.Do(func() { close(release) }) }
	defer unblock()
	upstream := embeddingTestServer(t, func(inputs []string) [][]float32 {
		vectors := make([][]float32, len(inputs))
		for i, input := range inputs {
			switch {
			case input == query:
				if queryCalls.Add(1) == 1 {
					close(arrived)
					select {
					case <-release:
					case <-ctx.Done():
						return nil
					}
				}
				vectors[i] = []float32{1, 0}
			case strings.Contains(input, "page 1") != rotated.Load():
				vectors[i] = []float32{1, 0}
			default:
				vectors[i] = []float32{0, 1}
			}
		}
		return vectors
	})
	rebuild := func() {
		t.Helper()
		report, err := engine.RebuildCourseIndex(ctx, courseID, "fixture", upstream.URL, "model")
		if err != nil || report.EmbeddedNew != 2 {
			t.Fatalf("publication: %+v %v", report, err)
		}
	}
	rebuild()
	type outcome struct {
		search SearchResult
		err    error
	}
	result := make(chan outcome, 1)
	go func() {
		search, err := engine.HybridSearch(ctx, courseID, query, 1, SearchOptions{
			EmbeddingKey: "fixture", EmbeddingBaseURL: upstream.URL, EmbeddingModel: "model",
		})
		result <- outcome{search: search, err: err}
	}()
	select {
	case <-arrived:
	case <-ctx.Done():
		t.Fatal("query embedding did not reach the fixture provider")
	}
	rotated.Store(true)
	rebuild()
	unblock()
	select {
	case got := <-result:
		if got.err != nil || len(got.search.Hits) != 1 || got.search.Hits[0].PageNo != 2 || queryCalls.Load() != 2 {
			t.Fatalf("late query used an earlier publication: %+v %v, provider calls %d", got.search, got.err, queryCalls.Load())
		}
	case <-ctx.Done():
		t.Fatal("query with replaced publication did not finish")
	}
}
