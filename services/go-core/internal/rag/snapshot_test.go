package rag

import (
	"context"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSnapshotEvidenceLifecycle(t *testing.T) {
	ctx := context.Background()
	e, r, id := embeddingTestCourse(t)
	other, err := r.CreateCourse(ctx, "RAG102", "RAG Test", "")
	if err != nil {
		t.Fatal(err)
	}
	var target repo.Snapshot
	for _, course := range []string{other.ID, id} {
		l, err := r.CreateLecture(ctx, course, "same", "live")
		if err != nil {
			t.Fatal(err)
		}
		target, err = r.CreateSnapshot(ctx, repo.Snapshot{LectureID: l.ID, TimestampMS: 71000, ImagePath: "local", OCRMarkdown: "regression Bellman gradient descent 课堂向量与插值"})
		if err != nil {
			t.Fatal(err)
		}
	}
	var durations []time.Duration
	for range 10 {
		for _, q := range []string{"回归", "贝尔曼", "梯度下降", "向量", "向量题", "向量习题"} {
			start := time.Now()
			res, err := e.HybridSearch(ctx, id, q, 5, SearchOptions{LocalOnly: true})
			durations = append(durations, time.Since(start))
			if err != nil || len(res.Hits) != 1 || res.Hits[0].SourceID != target.ID || res.Hits[0].LectureID != target.LectureID || res.Hits[0].TimestampMS != 71000 || !strings.Contains(res.Hits[0].Citation, "快照 01:11") {
				t.Fatalf("%s %+v %v", q, res, err)
			}
		}
	}
	slices.Sort(durations)
	t.Logf("offline 6/6 recall, 60 searches p95=%s", durations[56])
	c, err := collectCourseCandidates(ctx, e.store.DB(), id)
	if err != nil || len(c) != 1 || c[0].SourceID != target.ID {
		t.Fatalf("%+v %v", c, err)
	}
	v := []float32{1, 0}
	if err := e.UpsertPrecomputedEmbedding(ctx, id, "snapshot", target.ID, "", "same", target.OCRMarkdown, "m", v, 0, target.LectureID, 71000); err != nil {
		t.Fatal(err)
	}
	matches := func() int {
		return len(e.vectorSearch(ctx, id, precomputedSpace("m"), v, "unrelated", 3, 512, false, nil))
	}
	if matches() != 1 {
		t.Fatal("snapshot vector missing")
	}
	db := e.store.DB()
	if _, err = db.Exec("UPDATE snapshots SET ocr_markdown='edited' WHERE id=?", target.ID); err != nil {
		t.Fatal(err)
	}
	check := func(q string, n int) {
		t.Helper()
		hits, err := r.SearchCourseKnowledge(ctx, id, q, 10)
		if err != nil || len(hits) != n {
			t.Fatalf("%s %+v %v", q, hits, err)
		}
	}
	if matches() != 0 {
		t.Fatal("old embedding")
	}
	check("regression", 0)
	check("edited", 1)
	if _, err = db.Exec("DELETE FROM snapshots WHERE id=?", target.ID); err != nil {
		t.Fatal(err)
	}
	check("edited", 0)
	_, _, err = r.CreateDocumentWithPages(ctx, repo.Document{CourseID: id, DocType: "slides", Title: "same", FilePath: "d", SHA256: "d"}, []repo.DocumentPage{{PageNo: 1, RawText: "discarded", IsOverlayFrame: true, RepresentativePageNo: 2}, {PageNo: 2, RawText: "decoration", CleanText: "清洗文本", EnhancedMarkdown: "enhanced"}})
	if err != nil {
		t.Fatal(err)
	}
	check("discarded", 0)
	check("decoration", 0)
	check("清洗", 1)
	check("enhanced", 1)
	c, err = collectCourseCandidates(ctx, db, id)
	if err != nil || len(c) != 1 || c[0].Text != "enhanced\n\n清洗文本" {
		t.Fatalf("%+v %v", c, err)
	}
}
