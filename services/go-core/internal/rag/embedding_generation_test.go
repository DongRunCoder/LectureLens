package rag

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestManualEmbeddingRebuildReplacesSameDimensionCache(t *testing.T) {
	ctx := context.Background()
	engine, repository, courseID := embeddingTestCourse(t)
	addEmbeddingPages(t, repository, courseID, "Initial vector fixture", 1)
	var rotated atomic.Bool
	const query = "subatomic charging correlation"
	endpoint := embeddingTestServer(t, func(inputs []string) [][]float32 {
		var vectors [][]float32
		for _, input := range inputs {
			if rotated.Load() || input == query {
				vectors = append(vectors, []float32{0, 1})
			} else {
				vectors = append(vectors, []float32{1, 0})
			}
		}
		return vectors
	})
	opts := SearchOptions{EmbeddingKey: "fixture", EmbeddingBaseURL: endpoint.URL, EmbeddingModel: "fixture-model"}
	rebuild := func() IndexReport {
		t.Helper()
		report, err := engine.RebuildCourseIndex(ctx, courseID, "fixture", endpoint.URL, "fixture-model")
		if err != nil || report.DegradedReason != "" {
			t.Fatalf("rebuild: %+v, %v", report, err)
		}
		return report
	}
	rebuild()
	rotated.Store(true)
	if report := rebuild(); report.EmbeddedNew != 1 || report.SkippedCached != 0 {
		t.Fatalf("explicit rebuild did not refresh equal-dimension vectors: %+v", report)
	}
	found, err := engine.HybridSearch(ctx, courseID, query, 5, opts)
	if err != nil || len(found.Hits) != 1 || found.Hits[0].FTSRank != 0 {
		t.Fatalf("new provider vectors did not drive semantic retrieval: %+v, %v", found, err)
	}
}

func TestManualEmbeddingRebuildKeepsPublishedBackupWhenPrimaryRecovers(t *testing.T) {
	ctx := context.Background()
	engine, repository, courseID := embeddingTestCourse(t)
	addEmbeddingPages(t, repository, courseID, "Oxidation fixture", 2)
	var offline atomic.Bool
	var primaryCalls atomic.Int32
	primary := embeddingTestServer(t, func(inputs []string) [][]float32 {
		primaryCalls.Add(1)
		if offline.Load() {
			return nil
		}
		return repeatEmbedding(len(inputs), []float32{1, 0})
	})
	secondary := embeddingTestServer(t, func(inputs []string) [][]float32 {
		return repeatEmbedding(len(inputs), []float32{0, 1})
	})
	model := "fixture-model"
	engine.SetEmbeddingChainResolver(func() []EmbeddingRouteTarget {
		return []EmbeddingRouteTarget{{Provider: "backup", BaseURL: secondary.URL, APIKey: "backup", Model: model}}
	})
	rebuild := func() IndexReport {
		t.Helper()
		report, err := engine.RebuildCourseIndex(ctx, courseID, "primary", primary.URL, model)
		if err != nil || report.DegradedReason != "" {
			t.Fatalf("rebuild: %+v, %v", report, err)
		}
		return report
	}
	rebuild()
	offline.Store(true)
	if result := rebuild(); result.Provider != "backup" {
		t.Fatalf("outage did not publish the backup: %+v", result)
	}
	offline.Store(false)
	prior := primaryCalls.Load()
	result, err := engine.HybridSearch(ctx, courseID, "surge mitigation", 3,
		SearchOptions{EmbeddingKey: "primary", EmbeddingBaseURL: primary.URL, EmbeddingModel: model})
	if err != nil || len(result.Hits) != 2 || result.Mode != "hybrid_rrf" || primaryCalls.Load() != prior {
		t.Fatalf("a recovered primary displaced the published backup index: %+v, %v", result, err)
	}
}

func TestEmbeddingRebuildResumesUnpublishedBatchesAfterReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "resume.db")
	store, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	repository := repo.New(store)
	course, err := repository.CreateCourse(ctx, "RESUME", "Resume course", "")
	if err != nil {
		t.Fatal(err)
	}
	addEmbeddingPages(t, repository, course.ID, "Durable batch", 14)
	var offline atomic.Bool
	var mu sync.Mutex
	var sizes []int
	upstream := embeddingTestServer(t, func(inputs []string) [][]float32 {
		mu.Lock()
		sizes = append(sizes, len(inputs))
		mu.Unlock()
		if offline.Load() && len(inputs) < 12 {
			return nil
		}
		return repeatEmbedding(len(inputs), []float32{0, 1})
	})
	offline.Store(true)
	engine := NewEngine(store, repository, nil)
	if report, err := engine.RebuildCourseIndex(ctx, course.ID, "fixture", upstream.URL, "model"); err != nil || report.DegradedReason == "" || countEmbeddings(t, engine, course.ID) != 0 {
		t.Fatalf("interruption published an incomplete index: %+v, %v", report, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	repository = repo.New(store)
	engine = NewEngine(store, repository, nil)
	offline.Store(false)
	if report, err := engine.RebuildCourseIndex(ctx, course.ID, "fixture", upstream.URL, "model"); err != nil || report.EmbeddedNew != 14 || strings.TrimSpace(report.DegradedReason) != "" {
		t.Fatalf("retry did not publish the complete staged index: %+v, %v", report, err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, size := range sizes[2:] {
		if size >= 12 {
			t.Fatalf("restart uploaded the first committed batch again: %v", sizes)
		}
	}
}
