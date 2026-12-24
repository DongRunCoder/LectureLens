package rag

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestEmbeddingSpacesAndQueryFailover(t *testing.T) {
	ctx := context.Background()
	eng, r, courseID := embeddingTestCourse(t)
	addEmbeddingPages(t, r, courseID, "first", 1)
	var primaryMode, primaryCalls, secondaryCalls atomic.Int32
	primary := embeddingTestServer(t, func(inputs []string) [][]float32 {
		primaryCalls.Add(1)
		switch primaryMode.Load() {
		case 1:
			return nil
		case 2:
			return repeatEmbedding(len(inputs), []float32{1, 1})
		default:
			return repeatEmbedding(len(inputs), []float32{1, 0, 0})
		}
	})
	secondary := embeddingTestServer(t, func(inputs []string) [][]float32 {
		secondaryCalls.Add(1)
		return repeatEmbedding(len(inputs), []float32{0, 1, 0})
	})
	const model = "same-model"
	if result, err := eng.IndexCourse(ctx, courseID, "primary", primary.URL, model); err != nil || result.EmbeddedNew != 1 {
		t.Fatalf("primary index: %+v, %v", result, err)
	}
	addEmbeddingPages(t, r, courseID, "second", 1)
	if result, err := eng.IndexCourse(ctx, courseID, "secondary", secondary.URL+"/embeddings", model); err != nil || result.EmbeddedNew != 2 || result.SkippedCached != 0 {
		t.Fatalf("same model on another endpoint must have a separate cache: %+v, %v", result, err)
	}
	if result, err := eng.IndexCourse(ctx, courseID, "secondary", secondary.URL+"/", model); err != nil || result.EmbeddedNew != 0 || result.SkippedCached != 2 {
		t.Fatalf("alternate spelling of the same endpoint must hit cache: %+v, %v", result, err)
	}

	eng.SetEmbeddingChainResolver(func() []EmbeddingRouteTarget {
		return []EmbeddingRouteTarget{{BaseURL: secondary.URL, APIKey: "secondary", Model: model}}
	})
	opts := SearchOptions{EmbeddingKey: "primary", EmbeddingBaseURL: primary.URL, EmbeddingModel: model}
	result, err := eng.HybridSearch(ctx, courseID, "needle", 5, opts)
	if err != nil || result.Mode != "hybrid_rrf" || len(result.Hits) != 2 || primaryCalls.Load() != 1 {
		t.Fatalf("partial primary must not mask complete secondary: %+v, %v primary calls=%d", result, err, primaryCalls.Load())
	}
	if result, err := eng.IndexCourse(ctx, courseID, "primary", primary.URL, model); err != nil || result.EmbeddedNew != 1 || result.SkippedCached != 1 {
		t.Fatalf("refresh primary index: %+v, %v", result, err)
	}
	for _, mode := range []int32{1, 2} {
		primaryMode.Store(mode)
		beforePrimary, beforeSecondary := primaryCalls.Load(), secondaryCalls.Load()
		result, err := eng.HybridSearch(ctx, courseID, "needle", 5, opts)
		if err != nil || result.Mode != "hybrid_rrf" || len(result.Hits) != 2 || primaryCalls.Load() != beforePrimary+1 || secondaryCalls.Load() != beforeSecondary+1 {
			t.Fatalf("query mode %d must fall back from empty or incompatible primary response: %+v, %v", mode, result, err)
		}
	}
}

func TestIndexPublishesOnlyCompleteEmbeddingBatches(t *testing.T) {
	eng, r, courseID := embeddingTestCourse(t)
	addEmbeddingPages(t, r, courseID, "course", 14)
	primary := embeddingTestServer(t, func(inputs []string) [][]float32 {
		if len(inputs) == 12 {
			return repeatEmbedding(12, []float32{1, 0})
		}
		return [][]float32{{1, 0}}
	})
	secondary := embeddingTestServer(t, func(inputs []string) [][]float32 {
		return repeatEmbedding(len(inputs), []float32{0, 1, 0})
	})
	eng.SetEmbeddingChainResolver(func() []EmbeddingRouteTarget {
		return []EmbeddingRouteTarget{{Provider: "secondary", BaseURL: secondary.URL, APIKey: "second", Model: "model"}}
	})
	report, err := eng.IndexCourse(context.Background(), courseID, "first", primary.URL, "model")
	if err != nil || report.Provider != "secondary" || report.EmbeddedNew != 14 || len(report.FailoverLog) != 1 {
		t.Fatalf("partial batch must cause complete secondary rebuild: %+v, %v", report, err)
	}
	if count := countEmbeddings(t, eng, courseID); count != 14 {
		t.Fatalf("partial first provider vectors persisted after failover: got %d total", count)
	}
}

func TestRebuildReplacesCacheWhenDimensionsChange(t *testing.T) {
	ctx := context.Background()
	eng, r, courseID := embeddingTestCourse(t)
	addEmbeddingPages(t, r, courseID, "first", 2)
	var mode, calls atomic.Int32
	server := embeddingTestServer(t, func(inputs []string) [][]float32 {
		calls.Add(1)
		if mode.Load() == 0 {
			return repeatEmbedding(len(inputs), []float32{1, 0})
		}
		return repeatEmbedding(len(inputs), []float32{1, 0, 0})
	})
	if report, err := eng.IndexCourse(ctx, courseID, "key", server.URL, "model"); err != nil || report.EmbeddedNew != 2 {
		t.Fatalf("initial index: %+v, %v", report, err)
	}
	mode.Store(1)
	if report, err := eng.IndexCourse(ctx, courseID, "key", server.URL, "model"); err != nil || report.SkippedCached != 2 || calls.Load() != 1 {
		t.Fatalf("ordinary indexing should keep its incremental cache behavior: %+v, %v", report, err)
	}
	if report, err := eng.RebuildCourseIndex(ctx, courseID, "key", server.URL, "model"); err != nil || report.EmbeddedNew != 2 || report.SkippedCached != 0 || calls.Load() != 2 {
		t.Fatalf("manual rebuild must replace stale-dimension vectors: %+v, %v", report, err)
	}
	var count int
	if err := eng.store.DB().QueryRow(`SELECT COUNT(*) FROM knowledge_embeddings WHERE course_id = ? AND dimensions = 3`, courseID).Scan(&count); err != nil || count != 2 {
		t.Fatalf("expected complete new dimensions: count=%d, err=%v", count, err)
	}
}

func TestEmbeddingDeletionInvalidatesSlidesAndTranscript(t *testing.T) {
	ctx := context.Background()
	eng, r, courseID := embeddingTestCourse(t)
	doc := addEmbeddingPages(t, r, courseID, "lectures", 1)
	lecture, err := r.CreateLecture(ctx, courseID, "Original lecture", "live")
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.InsertTranscriptSegments(ctx, lecture.ID, []repo.TranscriptSegment{
		{SeqIndex: 1, StartMS: 1000, EndMS: 4000, RawText: "Transcript only material"},
	})
	if err != nil {
		t.Fatal(err)
	}
	server := embeddingTestServer(t, func(inputs []string) [][]float32 {
		return repeatEmbedding(len(inputs), []float32{1, 0})
	})
	if result, err := eng.IndexCourse(ctx, courseID, "key", server.URL, "model"); err != nil || result.EmbeddedNew != 2 {
		t.Fatalf("initial index: %+v, %v", result, err)
	}
	if _, err := eng.store.DB().Exec(`UPDATE transcript_segments SET repaired_text = 'Updated transcript' WHERE lecture_id = ?`, lecture.ID); err != nil {
		t.Fatal(err)
	}
	if got := countEmbeddings(t, eng, courseID); got != 1 {
		t.Fatalf("edited transcript remains cached, embeddings=%d", got)
	}
	if result, err := eng.IndexCourse(ctx, courseID, "key", server.URL, "model"); err != nil || result.EmbeddedNew != 1 || result.SkippedCached != 1 {
		t.Fatalf("reindex after transcript edit: %+v, %v", result, err)
	}
	if err := r.DeleteDocument(ctx, doc.ID); err != nil {
		t.Fatal(err)
	}
	if got := countEmbeddings(t, eng, courseID); got != 1 {
		t.Fatalf("deleted document remains cached, embeddings=%d", got)
	}
	if err := r.DeleteLecture(ctx, lecture.ID); err != nil {
		t.Fatal(err)
	}
	if got := countEmbeddings(t, eng, courseID); got != 0 {
		t.Fatalf("deleted transcript remains cached, embeddings=%d", got)
	}
}

func TestEmbeddingUsesOnlyCurrentTrustedRepair(t *testing.T) {
	ctx := context.Background()
	eng, r, courseID := embeddingTestCourse(t)
	lecture, err := r.CreateLecture(ctx, courseID, "Lecture", "live")
	if err != nil {
		t.Fatal(err)
	}
	segments, err := r.InsertTranscriptSegments(ctx, lecture.ID, []repo.TranscriptSegment{{
		StartMS: 1000, EndMS: 2000, RawText: "Original transcript", ZhTranslation: "原始译文",
	}})
	if err != nil {
		t.Fatal(err)
	}
	segmentID := segments[0].ID
	server := embeddingTestServer(t, func(inputs []string) [][]float32 {
		return repeatEmbedding(len(inputs), []float32{1, 0})
	})
	assertIndex := func(want string) {
		t.Helper()
		if report, err := eng.IndexCourse(ctx, courseID, "test", server.URL, "model"); err != nil || report.EmbeddedNew != 1 {
			t.Fatalf("index transcript: %+v, %v", report, err)
		}
		var got string
		if err := eng.store.DB().QueryRow(`SELECT content_text FROM knowledge_embeddings WHERE source_id = ?`, segmentID).Scan(&got); err != nil || got != want {
			t.Fatalf("indexed %q want %q: %v", got, want, err)
		}
	}
	if err := r.ApplySegmentRepair(ctx, segmentID, "", "Awaiting approval", "候选译文", "[]", 0.65); err != nil {
		t.Fatal(err)
	}
	assertIndex("Original transcript | 原始译文")
	current, err := r.ListTranscriptSegments(ctx, lecture.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.VerifySegmentRepair(ctx, segmentID, current[0].RepairRevision); err != nil {
		t.Fatal(err)
	}
	assertIndex("Awaiting approval | 候选译文")
	if err := r.ApplySegmentRepair(ctx, segmentID, "", "Awaiting approval", "新候选译文", "[]", .65); err != repo.ErrRepairRevisionConflict {
		t.Fatal(err)
	}
	var kept string
	if err := eng.store.DB().QueryRow(`SELECT content_text FROM knowledge_embeddings WHERE source_id=?`, segmentID).Scan(&kept); err != nil || kept != "Awaiting approval | 候选译文" {
		t.Fatal(kept, err)
	}
	if err := r.RevertSegmentRepair(ctx, segmentID, current[0].RepairRevision); err != nil {
		t.Fatal(err)
	}
	if err := r.ApplySegmentRepair(ctx, segmentID, "", "Awaiting approval", "新候选译文", "[]", 0.65); err != nil {
		t.Fatal(err)
	}
	assertIndex("Original transcript | 原始译文")
	current, err = r.ListTranscriptSegments(ctx, lecture.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.EditSegment(ctx, segmentID, current[0].RepairRevision, "Manual revision"); err != nil {
		t.Fatal(err)
	}
	assertIndex("Manual revision")
}

func TestIndexDoesNotPublishSourceDeletedDuringEmbedding(t *testing.T) {
	ctx := context.Background()
	eng, r, courseID := embeddingTestCourse(t)
	doc := addEmbeddingPages(t, r, courseID, "disappearing", 1)
	deleted := make(chan error, 1)
	server := embeddingTestServer(t, func(inputs []string) [][]float32 {
		deleted <- r.DeleteDocument(ctx, doc.ID)
		return repeatEmbedding(len(inputs), []float32{1, 0})
	})
	report, err := eng.IndexCourse(ctx, courseID, "key", server.URL, "model")
	select {
	case deleteErr := <-deleted:
		if deleteErr != nil {
			t.Fatal(deleteErr)
		}
	default:
		t.Fatalf("index did not call the provider: %+v, %v", report, err)
	}
	if err != nil || report.EmbeddedNew != 0 || !strings.Contains(report.DegradedReason, "发生变化") || countEmbeddings(t, eng, courseID) != 0 {
		t.Fatalf("published an obsolete source snapshot: %+v, %v", report, err)
	}
}

func embeddingTestCourse(t *testing.T) (*Engine, *repo.Repository, string) {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "embeddings.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	r := repo.New(store)
	course, err := r.CreateCourseWithSkill(context.Background(), "RAG101", "RAG Test", "2026", "general-academic")
	if err != nil {
		t.Fatal(err)
	}
	return NewEngine(store, r, nil), r, course.ID
}

func addEmbeddingPages(t *testing.T, r *repo.Repository, courseID, title string, count int) repo.Document {
	t.Helper()
	pages := make([]repo.DocumentPage, count)
	for i := range pages {
		pages[i] = repo.DocumentPage{PageNo: i + 1, RawText: fmt.Sprintf("%s test material page %d", title, i+1)}
	}
	doc, _, err := r.CreateDocumentWithPages(context.Background(), repo.Document{
		CourseID: courseID, DocType: "slides", Title: title, FilePath: title + ".pdf", SHA256: title,
	}, pages)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func countEmbeddings(t *testing.T, eng *Engine, courseID string) int {
	t.Helper()
	var count int
	if err := eng.store.DB().QueryRow(`SELECT COUNT(*) FROM knowledge_embeddings WHERE course_id = ?`, courseID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func embeddingTestServer(t *testing.T, vectors func([]string) [][]float32) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		data := make([]map[string]any, 0, len(payload.Input))
		for i, vector := range vectors(payload.Input) {
			data = append(data, map[string]any{"index": i, "embedding": vector})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(server.Close)
	return server
}

func repeatEmbedding(count int, vector []float32) [][]float32 {
	out := make([][]float32, count)
	for i := range out {
		out[i] = vector
	}
	return out
}
