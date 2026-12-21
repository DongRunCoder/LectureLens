package repo

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
)

func TestAudioChunksTranscriptsAndRecovery(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	r := New(store)
	ctx := context.Background()
	course, err := r.CreateCourse(ctx, "CS 229", "Machine Learning", "2026 Fall")
	if err != nil {
		t.Fatalf("create course: %v", err)
	}
	lec, err := r.CreateLecture(ctx, course.ID, "Week 1: Gradient Descent", "live")
	if err != nil {
		t.Fatalf("create lecture: %v", err)
	}

	if err := r.UpdateLectureState(ctx, lec.ID, "recording", 5000); err != nil {
		t.Fatalf("set recording: %v", err)
	}
	chunk, err := r.UpsertAudioChunk(ctx, AudioChunk{
		LectureID: lec.ID,
		SeqIndex:  0,
		StartMS:   0,
		EndMS:     5000,
		FilePath:  "media/chunk-0000.wav",
		ASRStatus: "pending_offline",
		SHA256:    "abc123",
	})
	if err != nil {
		t.Fatalf("upsert chunk: %v", err)
	}

	segs, err := r.InsertTranscriptSegments(ctx, lec.ID, []TranscriptSegment{
		{ChunkID: chunk.ID, StartMS: 0, EndMS: 4800, RawText: "Gradient descent minimizes the loss function."},
	})
	if err != nil || len(segs) != 1 {
		t.Fatalf("insert segments: %v len=%d", err, len(segs))
	}

	if err := r.UpdateSegmentTranslations(ctx, map[string]string{segs[0].ID: "梯度下降用于最小化损失函数。"}); err != nil {
		t.Fatalf("update translation: %v", err)
	}

	// Verify FTS5 index synced both English raw_text and Chinese translation.
	var hits int
	if err := store.DB().QueryRowContext(ctx, `SELECT COUNT(1) FROM transcript_fts WHERE transcript_fts MATCH 'Gradient'`).Scan(&hits); err != nil || hits != 1 {
		t.Fatalf("expected 1 FTS hit, got %d err=%v", hits, err)
	}

	// Verify crash recovery transitions recording -> recovered.
	recovered, err := r.RecoverInterruptedLectures(ctx)
	if err != nil || recovered != 1 {
		t.Fatalf("expected 1 recovered lecture, got %d err=%v", recovered, err)
	}
	after, err := r.GetLecture(ctx, lec.ID)
	if err != nil || after.Status != "recovered" || after.DurationMS != 5000 {
		t.Fatalf("unexpected lecture state after recovery: %+v err=%v", after, err)
	}

	// Verify glossary upsert & frequency increment.
	term1, err := r.UpsertGlossaryTerm(ctx, course.ID, "Hessian matrix", "海森矩阵", "二阶偏导数矩阵")
	if err != nil || term1.Frequency != 1 {
		t.Fatalf("first glossary upsert failed: %+v err=%v", term1, err)
	}
	term2, err := r.UpsertGlossaryTerm(ctx, course.ID, "Hessian matrix", "", "")
	if err != nil || term2.Frequency != 2 {
		t.Fatalf("second glossary upsert should increment frequency: %+v err=%v", term2, err)
	}
	terms, err := r.ListCourseGlossary(ctx, course.ID)
	if err != nil || len(terms) != 1 {
		t.Fatalf("list glossary: %v len=%d", err, len(terms))
	}
}

func TestAudioCompletionCommitsSegmentsAndRetainsPartialTranslation(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(filepath.Join(t.TempDir(), "audio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := New(store)
	course, err := r.CreateCourse(ctx, "CS 10", "Algorithms", "")
	if err != nil {
		t.Fatal(err)
	}
	lecture, err := r.CreateLecture(ctx, course.ID, "Sorting", "live")
	if err != nil {
		t.Fatal(err)
	}
	chunk, err := r.UpsertAudioChunk(ctx, AudioChunk{
		LectureID: lecture.ID, SeqIndex: 0, StartMS: 0, EndMS: 5000,
		FilePath: "chunk.wav", ASRStatus: "saved", TranslationPending: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	first := TranscriptSegment{ChunkID: chunk.ID, StartMS: 0, EndMS: 2000, RawText: "Stable sorting."}
	second := TranscriptSegment{ChunkID: chunk.ID, StartMS: 2300, EndMS: 4500, RawText: "Merge runs."}
	invalid := second
	invalid.RawText = ""
	if _, err := r.CompleteAudioChunk(ctx, chunk, []TranscriptSegment{first, invalid}); err == nil {
		t.Fatal("invalid transcription unexpectedly committed")
	}
	stillSaved, _ := r.GetAudioChunk(ctx, lecture.ID, chunk.ID)
	before, _ := r.ListChunkTranscriptSegments(ctx, chunk.ID)
	if stillSaved.ASRStatus != "saved" || len(before) != 0 {
		t.Fatalf("failed transaction partially committed: chunk=%+v segments=%+v", stillSaved, before)
	}
	inserted, err := r.CompleteAudioChunk(ctx, chunk, []TranscriptSegment{first, second})
	if err != nil || len(inserted) != 2 {
		t.Fatalf("completion failed: segments=%+v err=%v", inserted, err)
	}
	partial := map[string]string{inserted[0].ID: "稳定排序。"}
	if applied, pending, err := r.CompleteAudioTranslation(ctx, chunk.ID, partial); err != nil || !pending || !applied[inserted[0].ID] {
		t.Fatalf("first translation should leave the rest queued: applied=%+v pending=%t err=%v", applied, pending, err)
	}
	partial[inserted[0].ID] = "不应覆盖现有译文。"
	partial[inserted[1].ID] = "合并顺序段。"
	if applied, pending, err := r.CompleteAudioTranslation(ctx, chunk.ID, partial); err != nil || pending || len(applied) != 1 || !applied[inserted[1].ID] {
		t.Fatalf("retry should only write the missing translation: applied=%+v pending=%t err=%v", applied, pending, err)
	}
	segments, err := r.ListChunkTranscriptSegments(ctx, chunk.ID)
	if err != nil || len(segments) != 2 || segments[0].ZhTranslation != "稳定排序。" || segments[1].ZhTranslation != "合并顺序段。" {
		t.Fatalf("translations after retry: segments=%+v err=%v", segments, err)
	}
}
