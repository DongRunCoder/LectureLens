package repair

import (
	"context"
	"encoding/json"
	"fmt"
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
	lowConfidence := EvaluateRepair("The Hesian matrix is symmetric.", "The Hessian matrix is symmetric.", 0.699, nil)
	if !lowConfidence.NeedsReview || lowConfidence.Confidence >= MinSafeConfidence {
		t.Fatalf("rounded confidence must retain the review flag, got %+v", lowConfidence)
	}
}

func TestResumablePipelinePreservesOriginalDespiteLegacyAutoDelete(t *testing.T) {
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
	audio := "RIFF\x24\x00\x00\x00WAVEfmt "
	if err := os.WriteFile(audioPath, []byte(audio), 0o600); err != nil {
		t.Fatal(err)
	}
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
			"model":   "deepseek-chat",
			"choices": []map[string]any{{"message": map[string]any{"content": string(content)}}},
			"usage":   map[string]any{"prompt_tokens": 200, "prompt_cache_hit_tokens": 0, "completion_tokens": 90},
		})
	}))
	defer dsSrv.Close()

	pipe := NewPipeline(r, llm.NewDeepSeekClient(dsSrv.URL, r))
	res, err := pipe.RunLectureRepair(ctx, lec.ID, doc.ID, "sk-test")
	if err != nil {
		t.Fatalf("pipeline failed: %v", err)
	}
	if res.AlignedCount != 1 || res.RepairedCount != 1 || res.AudioCleaned != 0 {
		t.Fatalf("unexpected pipeline result: %+v", res)
	}
	if !strings.Contains(res.SummaryMarkdown, "正定海森矩阵") {
		t.Fatalf("expected beyond_slides insight in summary, got: %s", res.SummaryMarkdown)
	}
	if actual, err := os.ReadFile(audioPath); err != nil || string(actual) != audio {
		t.Fatalf("original audio changed after repair: %v", err)
	}
	keptChunk, err := r.GetAudioChunk(ctx, lec.ID, chunk.ID)
	if err != nil || keptChunk != chunk {
		t.Fatalf("audio chunk timeline changed after repair: %+v, %v", keptChunk, err)
	}

	// Verify raw_text remained immutable and revert restores cleanly.
	afterSegs, _ := r.ListTranscriptSegments(ctx, lec.ID)
	if got := afterSegs[0]; got.ChunkID != chunk.ID || got.StartMS != segs[0].StartMS || got.EndMS != segs[0].EndMS {
		t.Fatalf("repair moved the sentence on the audio timeline: %+v", got)
	}
	if afterSegs[0].RawText != "The Hesian matrix determines local curvature." {
		t.Fatalf("raw_text must never be mutated, got %q", afterSegs[0].RawText)
	}
	if afterSegs[0].RepairedText != "The Hessian matrix determines local curvature." {
		t.Fatalf("expected repaired_text updated, got %+v", afterSegs[0])
	}
	if err := r.RevertSegmentRepair(ctx, afterSegs[0].ID, afterSegs[0].RepairRevision); err != nil {
		t.Fatalf("revert failed: %v", err)
	}
	reverted, _ := r.ListTranscriptSegments(ctx, lec.ID)
	if reverted[0].RepairedText != "" || reverted[0].IsUserVerified || reverted[0].RepairRevision <= afterSegs[0].RepairRevision {
		t.Fatalf("unexpected reverted segment: %+v", reverted[0])
	}
}

func TestRepairPausesWithAudioIntactAndResumesOnlyIncompletePages(t *testing.T) {
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "repair.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	ctx := context.Background()
	course, err := r.CreateCourse(ctx, "MA 202", "Numerical Analysis", "2026 Fall")
	if err != nil {
		t.Fatal(err)
	}
	lecture, err := r.CreateLecture(ctx, course.ID, "Iterative Methods", "live")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SetLectureAutoDelete(ctx, lecture.ID, true); err != nil {
		t.Fatal(err)
	}
	audioPaths := []string{
		filepath.Join(tmp, "first.wav"), filepath.Join(tmp, "second.wav"), filepath.Join(tmp, "unprocessed.wav"),
	}
	chunkIDs := make([]string, 0, len(audioPaths))
	for i, path := range audioPaths {
		if err := os.WriteFile(path, []byte("RIFF\x24\x00\x00\x00WAVEfmt "), 0o600); err != nil {
			t.Fatal(err)
		}
		// A legacy 'done' chunk may still lack a durable transcript.
		chunk, err := r.UpsertAudioChunk(ctx, repo.AudioChunk{
			LectureID: lecture.ID, SeqIndex: i, StartMS: int64(i * 5000), EndMS: int64((i + 1) * 5000),
			FilePath: path, ASRStatus: "done",
		})
		if err != nil {
			t.Fatal(err)
		}
		chunkIDs = append(chunkIDs, chunk.ID)
	}
	firstSlideText := "Newton iteration solves nonlinear equations."
	secondSlideText := "Richardson iteration reduces the residual."
	input := make([]repo.TranscriptSegment, 0, 10)
	for i := 0; i < 9; i++ {
		input = append(input, repo.TranscriptSegment{
			ChunkID: chunkIDs[0], StartMS: int64(i * 500), EndMS: int64((i + 1) * 500), RawText: firstSlideText,
		})
	}
	input = append(input, repo.TranscriptSegment{
		ChunkID: chunkIDs[1], StartMS: 5000, EndMS: 9500, RawText: secondSlideText,
	})
	if _, err := r.InsertTranscriptSegments(ctx, lecture.ID, input); err != nil {
		t.Fatal(err)
	}
	doc, _, err := r.CreateDocumentWithPages(ctx, repo.Document{
		CourseID: course.ID, LectureID: lecture.ID, DocType: "slides", Title: "Lecture.pdf", SHA256: "iterative-methods",
	}, []repo.DocumentPage{
		{PageNo: 1, RawText: firstSlideText},
		{PageNo: 2, RawText: secondSlideText},
	})
	if err != nil {
		t.Fatal(err)
	}

	var failureMode atomic.Int32
	var firstPageCalls, secondPageCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var request struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil || len(request.Messages) != 2 {
			t.Errorf("unexpected repair request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var payload struct {
			SlideNo  int `json:"slide_no"`
			Segments []struct {
				ID      string `json:"id"`
				RawText string `json:"raw_text"`
			} `json:"segments"`
		}
		if err := json.Unmarshal([]byte(request.Messages[1].Content), &payload); err != nil || payload.SlideNo < 1 || payload.SlideNo > 2 {
			t.Errorf("unexpected page request: %+v %v", payload, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(payload.Segments) == 0 || len(payload.Segments) > 8 {
			t.Errorf("unexpected batch size: %d", len(payload.Segments))
		}
		repairs := make([]map[string]any, 0, len(payload.Segments))
		for _, segment := range payload.Segments {
			repairs = append(repairs, map[string]any{"id": segment.ID, "repaired_text": segment.RawText, "confidence": 0.95})
		}
		candidate, _ := json.Marshal(map[string]any{"repairs": repairs})
		if payload.SlideNo == 1 {
			firstPageCalls.Add(1)
		} else {
			secondPageCalls.Add(1)
			switch failureMode.Load() {
			case 0:
				candidate = []byte("invalid JSON")
			case 1:
				candidate = []byte(`{"repairs":[]}`)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   "deepseek-chat",
			"choices": []map[string]any{{"message": map[string]any{"content": string(candidate)}}},
		})
	}))
	defer upstream.Close()
	pipe := NewPipeline(r, llm.NewDeepSeekClient(upstream.URL, r))
	assertAudioIntact := func() {
		t.Helper()
		for _, path := range audioPaths {
			if _, err := os.Stat(path); err != nil {
				t.Errorf("original audio unavailable at %s: %v", path, err)
			}
		}
	}
	assertPaused := func(res RunResult, err error, code string, progress int) {
		t.Helper()
		if err != nil || res.Job.State != "paused" || res.Job.ErrorCode != code || res.Job.ProgressCurrent != progress || res.AudioCleaned != 0 {
			t.Fatalf("expected paused repair with code %s at page %d, got %+v, %v", code, progress, res, err)
		}
		saved, err := r.GetLecture(ctx, lecture.ID)
		if err != nil || saved.Status == "repaired" {
			t.Fatalf("incomplete run marked lecture repaired: %+v, %v", saved, err)
		}
		assertAudioIntact()
	}

	offline, err := pipe.RunLectureRepair(ctx, lecture.ID, doc.ID, "")
	assertPaused(offline, err, "repair_missing_api_key", 0)
	malformed, err := pipe.RunLectureRepair(ctx, lecture.ID, doc.ID, "sk-test")
	assertPaused(malformed, err, "repair_invalid_response", 1)
	failureMode.Store(1)
	incomplete, err := pipe.RunLectureRepair(ctx, lecture.ID, doc.ID, "sk-test")
	assertPaused(incomplete, err, "repair_invalid_response", 1)
	failureMode.Store(2)
	completed, err := pipe.RunLectureRepair(ctx, lecture.ID, doc.ID, "sk-test")
	if err != nil || completed.Job.State != "done" || completed.Job.ProgressCurrent != 2 || completed.AudioCleaned != 0 {
		t.Fatalf("retry should finish with unprocessed audio preserved: %+v, %v", completed, err)
	}
	if completed.Job.ID != offline.Job.ID || firstPageCalls.Load() != 2 || secondPageCalls.Load() != 5 {
		t.Fatalf("expected one resumed job and only incomplete page retried: first=%d second=%d, job=%+v", firstPageCalls.Load(), secondPageCalls.Load(), completed.Job)
	}
	assertAudioIntact()
}

func TestGuardCriticalChangesInLongAndShortStatements(t *testing.T) {
	for _, pair := range [][2]string{
		{"not convex", "convex"}, {"minimize", "maximize"}, {"x ≤ 2", "x > 2"}, {"x < 3", "x <= 3"},
		{"1e-8", "1e-9"}, {"-12.5%", "12.5%"}, {"x=3 and y=4", "x=4 and y=3"},
		{"decreasing", "increasing"}, {"不大于", "大于"}, {"not convex and smooth", "convex and not smooth"},
		{"x > 1 and y < 1", "x < 1 and y > 1"}, {"negative", "positive"}, {"isn’t zero", "is zero"},
	} {
		for _, prefix := range []string{"", "For the optimization case we have seen the following first order condition in the lecture on Monday "} {
			result := EvaluateRepair(prefix+pair[0], prefix+pair[1], .99, nil)
			if !result.NeedsReview || result.Confidence >= .7 {
				t.Errorf("%v accepted", pair)
			}
		}
	}
	for _, pair := range [][2]string{{"x ≤ 1.00", "x<=1"}, {"1e-3", "0.001"}, {"−42", "-42.0"}, {"x ≥ 1", "x \\geq 1.0"}, {"1,000", "1000"}, {"3.5%", "3.50%"}} {
		if out := EvaluateRepair(pair[0], pair[1], .97, nil); out.NeedsReview {
			t.Errorf("equivalent %v: %+v", pair, out)
		}
	}
}

func TestBoundedAlignmentBacktrackAndOffSlide(t *testing.T) {
	var pages []repo.DocumentPage
	var segs []repo.TranscriptSegment
	for i := 1; i <= 50; i++ {
		term := fmt.Sprintf("term%d", i)
		pages = append(pages, repo.DocumentPage{ID: term, PageNo: i, RawText: "topic " + term})
		if i <= 20 {
			segs = append(segs, repo.TranscriptSegment{ID: term, RawText: term})
		}
	}
	pages[2].RawText += " AI"
	segs = append(segs, repo.TranscriptSegment{ID: "repeat", RawText: "AI term3"})
	for i := range 180 {
		segs = append(segs, repo.TranscriptSegment{ID: fmt.Sprint(i), RawText: "Personal stories and campus activities", StartMS: int64(i) * 5000})
	}
	segs = append(segs, repo.TranscriptSegment{ID: "last", RawText: "term21"})
	got := AlignSegmentsToPages(segs, pages[:20])
	if len(got) != 21 || got["repeat"] != "term3" || got["term20"] != "term20" || got["last"] != "" {
		t.Fatal(got)
	}
}

func TestSummaryPrefersEnhancedAndPreservesMarkdownBlocks(t *testing.T) {
	pages := []repo.DocumentPage{{PageNo: 1, EnhancedMarkdown: "公式", RawText: "噪声", CleanText: "清洗"}, {PageNo: 2, CleanText: "干净", RawText: "页脚"}}
	got := buildLectureSummary(repo.Lecture{}, repo.Document{}, pages, map[int]string{1: "重点"}, []repo.Bookmark{{Tag: "confused"}})
	if !strings.Contains(got, "公式") || !strings.Contains(got, "干净") || strings.Contains(got, "噪声") || strings.Contains(got, "confused") || strings.Contains(got, "页脚") {
		t.Fatal(got)
	}
	for _, part := range strings.Split(got, "\n\n") {
		if strings.HasPrefix(part, "#") && strings.Contains(part, "\n") {
			t.Fatal("merged markdown", part)
		}
	}
}
