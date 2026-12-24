package rag

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
)

func TestAutoIndexRespectsRecordingAndWatermarks(t *testing.T) {
	ctx := context.Background()
	e, r, cid := embeddingTestCourse(t)
	var calls atomic.Int32
	srv := embeddingTestServer(t, func(x []string) [][]float32 { calls.Add(1); return repeatEmbedding(len(x), []float32{1, 0}) })
	e.SetEmbeddingChainResolver(func() []EmbeddingRouteTarget {
		return []EmbeddingRouteTarget{{APIKey: "key", BaseURL: srv.URL, Model: "model"}}
	})
	addEmbeddingPages(t, r, cid, "ready", 2)
	run := func(want int32) {
		t.Helper()
		if err := e.indexPending(ctx, nil); err != nil || calls.Load() != want {
			t.Fatalf("calls %d want %d: %v", calls.Load(), want, err)
		}
	}
	run(1)
	run(1)
	_, err := e.store.DB().Exec("INSERT INTO lectures(id,course_id,title,status,created_at,updated_at) VALUES('l',?,'lecture','recording','a','a'); INSERT INTO transcript_segments(id,lecture_id,seq_index,start_ms,end_ms,raw_text,created_at) VALUES('s','l',1,0,5000,'words','a')", cid)
	if err != nil {
		t.Fatal(err)
	}
	run(1)
	if err := r.UpdateLectureState(ctx, "l", "recorded", 5000); err != nil {
		t.Fatal(err)
	}
	job, err := r.CreateJob(ctx, "ppt_repair", "l:slides", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateJob(ctx, job.ID, "running", 0, 1, "{}", ""); err != nil {
		t.Fatal(err)
	}
	run(1)
	// Startup must release a crashed worker's lock without losing the checkpoint.
	if _, err := r.RecoverInterruptedLectures(ctx); err != nil {
		t.Fatal(err)
	}
	run(2)
	run(2)
	if _, err := e.store.DB().Exec("UPDATE documents SET parse_status='partial'; UPDATE document_pages SET enhanced_markdown='OCR' WHERE page_no=1"); err != nil {
		t.Fatal(err)
	}
	run(3)
	if countEmbeddings(t, e, cid) != 3 {
		t.Fatal("cached documents lost")
	}
}

func TestIndexerUsesTenItemCheckpointsAndResumesAfterKeyRotation(t *testing.T) {
	e, r, id := embeddingTestCourse(t)
	addEmbeddingPages(t, r, id, "queued", 21)
	sizes := make(chan int, 10)
	srv := embeddingTestServer(t, func(x []string) [][]float32 { sizes <- len(x); return repeatEmbedding(len(x), []float32{1, 0}) })
	key := "first"
	e.SetEmbeddingChainResolver(func() []EmbeddingRouteTarget {
		return []EmbeddingRouteTarget{{Provider: "qwen", APIKey: key, BaseURL: srv.URL, Model: "fixture"}}
	})
	e.embedder.breaker.Begin(embeddingRoute(srv.URL, "fixture"), key)(400)
	if err := e.indexPending(t.Context(), nil); err != nil || len(sizes) > 0 {
		t.Fatal("ignored cooldown", err)
	}
	key = "replacement"
	if err := e.indexPending(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	close(sizes)
	var got []int
	for size := range sizes {
		got = append(got, size)
	}
	if !slices.Equal(got, []int{10, 10, 1}) || countEmbeddings(t, e, id) != 21 {
		t.Fatal(got)
	}
}

// Exercise one scan and its consumer synchronously in the engine tests.
func (e *Engine) indexPending(ctx context.Context, guard embeddingGuard) error {
	return e.scanPending(ctx, guard, func(ctx context.Context, id, chain string) error {
		_, err := e.IndexScheduled(ctx, id, chain, guard)
		return err
	})
}
