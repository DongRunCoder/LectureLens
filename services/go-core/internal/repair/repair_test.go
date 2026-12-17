package repair

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

func TestMonotonicDPAlignmentAndDiffGuard(t *testing.T) {
	pages := []repo.DocumentPage{
		{ID: "p1", PageNo: 1, RawText: "Gradient descent and convex loss functions", Keywords: []string{"gradient", "convex"}},
		{ID: "p2", PageNo: 2, RawText: "Hessian matrix and Newton second order method", Keywords: []string{"hessian", "newton"}},
		{ID: "p3", PageNo: 3, RawText: "Regularization L1 Lasso and L2 Ridge penalty", Keywords: []string{"regularization", "lasso", "ridge"}},
	}
	segments := []repo.TranscriptSegment{
		{ID: "s1", StartMS: 0, RawText: "We minimize the convex loss using gradient descent."},
		{ID: "s2", StartMS: 5000, RawText: "Newton method uses the second order hessian matrix."},
		{ID: "s3", StartMS: 10000, RawText: "Add L2 ridge regularization penalty to prevent overfitting."},
	}

	aligned := AlignSegmentsToPages(segments, pages)
	if aligned["s1"] != "p1" || aligned["s2"] != "p2" || aligned["s3"] != "p3" {
		t.Fatalf("unexpected monotonic alignment: %+v", aligned)
	}

	// Conservative phonetic repair should pass cleanly.
	okGuard := EvaluateRepair(
		"The Hesian matrix is symmetric and positive definite.",
		"The Hessian matrix is symmetric and positive definite.",
		0.94,
		[]DiffItem{{From: "Hesian", To: "Hessian", Reason: "修正 Slide 2 术语拼写"}},
	)
	if okGuard.NeedsReview || okGuard.Confidence < 0.9 {
		t.Fatalf("expected clean conservative repair, got %+v", okGuard)
	}

	// Aggressive hallucinated rewrite (>45% edit ratio) must be flagged by Diff Guard.
	badGuard := EvaluateRepair(
		"The Hesian matrix is symmetric.",
		"Quantum entanglement completely replaces linear algebra in modern deep learning systems.",
		0.99,
		nil,
	)
	if !badGuard.NeedsReview || badGuard.Confidence > 0.65 {
		t.Fatalf("expected Diff Guard to flag hallucinated rewrite, got %+v", badGuard)
	}
}

func TestResumablePipelineImmutabilityAndAutoDelete(t *testing.T) {
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "repair.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	r := repo.New(store)
	ctx := context.Background()
	course, _ := r.CreateCourse(ctx, "CS 229", "Machine Learning", "2026 Fall")
	lec, _ := r.CreateLecture(ctx, course.ID, "Week 3 Optimization", "live")
	_ = r.SetLectureAutoDelete(ctx, lec.ID, true)

	audioPath := filepath.Join(tmp, "chunk-00000.wav")
	_ = os.WriteFile(audioPath, []byte("RIFF\x24\x00\x00\x00WAVEfmt "), 0o600)
	chunk, _ := r.UpsertAudioChunk(ctx, repo.AudioChunk{
		LectureID: lec.ID, SeqIndex: 0, StartMS: 0, EndMS: 5000, FilePath: audioPath, ASRStatus: "done",
	})
	segs, _ := r.InsertTranscriptSegments(ctx, lec.ID, []repo.TranscriptSegment{
		{ChunkID: chunk.ID, StartMS: 0, EndMS: 4500, RawText: "The Hesian matrix determines local curvature."},
	})
	doc, _, _ := r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, LectureID: lec.ID, DocType: "slides", Title: "Week3.pptx", FilePath: "Week3.pptx", SHA256: "deadbeef",
	}, []repo.DocumentPage{
		{PageNo: 1, RawText: "Hessian matrix and curvature condition", Keywords: []string{"hessian", "curvature"}},
	})

	var calls atomic.Int32
	dsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		content, _ := json.Marshal(map[string]any{
			"repairs": []map[string]any{
				{
					"id":            segs[0].ID,
					"repaired_text": "The Hessian matrix determines local curvature.",
					"zh":            "海森矩阵决定了局部曲率。",
					"confidence":    0.95,
					"diffs":         []map[string]string{{"from": "Hesian", "to": "Hessian", "reason": "依据 Slide 1 术语修正"}},
				},
			},
			"beyond_slides": "教授补充强调正定海森矩阵对应严格局部极小值，期中常考证明。",
		})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "deepseek-chat",
			"choices": []map[string]any{{"message": map[string]any{"content": string(content)}}},
			"usage": map[string]any{"prompt_tokens": 200, "prompt_cache_hit_tokens": 0, "completion_tokens": 90},
		})
	}))
	defer dsSrv.Close()

	pipe := NewPipeline(r, llm.NewDeepSeekClient(dsSrv.URL, r))
	res, err := pipe.RunLectureRepair(ctx, lec.ID, doc.ID, "sk-test")
	if err != nil {
		t.Fatalf("pipeline failed: %v", err)
	}
	if res.AlignedCount != 1 || res.RepairedCount != 1 || res.AudioCleaned != 1 {
		t.Fatalf("unexpected pipeline result: %+v", res)
	}
	if !strings.Contains(res.SummaryMarkdown, "正定海森矩阵") {
		t.Fatalf("expected beyond_slides insight in summary, got: %s", res.SummaryMarkdown)
	}
	if _, err := os.Stat(audioPath); !os.IsNotExist(err) {
		t.Fatalf("expected raw audio chunk to be deleted when audio_auto_delete=true")
	}

	// Verify raw_text remained immutable and revert restores cleanly.
	afterSegs, _ := r.ListTranscriptSegments(ctx, lec.ID)
	if afterSegs[0].RawText != "The Hesian matrix determines local curvature." {
		t.Fatalf("raw_text must never be mutated, got %q", afterSegs[0].RawText)
	}
	if afterSegs[0].RepairedText != "The Hessian matrix determines local curvature." {
		t.Fatalf("expected repaired_text updated, got %+v", afterSegs[0])
	}
	if err := r.RevertSegmentRepair(ctx, afterSegs[0].ID); err != nil {
		t.Fatalf("revert failed: %v", err)
	}
	reverted, _ := r.ListTranscriptSegments(ctx, lec.ID)
	if reverted[0].RepairedText != "" || !reverted[0].IsUserVerified {
		t.Fatalf("unexpected reverted segment: %+v", reverted[0])
	}
}
