package repo

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
)

func openTestRepo(t *testing.T) *Repository {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "repo.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return New(store)
}

func TestCoursesLecturesBookmarksAndCascade(t *testing.T) {
	ctx := context.Background()
	r := openTestRepo(t)

	course, err := r.CreateCourse(ctx, "CS 229", "Machine Learning", "2026 Fall")
	if err != nil {
		t.Fatalf("CreateCourse: %v", err)
	}
	lec, err := r.CreateLecture(ctx, course.ID, "Lecture 1: Linear Regression", "live")
	if err != nil {
		t.Fatalf("CreateLecture: %v", err)
	}
	bm, err := r.CreateBookmark(ctx, lec.ID, "confused", 125_000, "Why does Hessian need to be PSD?")
	if err != nil {
		t.Fatalf("CreateBookmark: %v", err)
	}

	courses, err := r.ListCourses(ctx)
	if err != nil || len(courses) != 1 || courses[0].LectureCount != 1 {
		t.Fatalf("unexpected courses: %+v err=%v", courses, err)
	}
	lecs, err := r.ListLectures(ctx, course.ID)
	if err != nil || len(lecs) != 1 || lecs[0].BookmarkCount != 1 || lecs[0].ConfusedCount != 1 {
		t.Fatalf("unexpected lectures: %+v err=%v", lecs, err)
	}

	if err := r.SetBookmarkResolved(ctx, bm.ID, true); err != nil {
		t.Fatalf("SetBookmarkResolved: %v", err)
	}
	lecs, _ = r.ListLectures(ctx, course.ID)
	if lecs[0].ConfusedCount != 0 {
		t.Fatalf("expected unresolved confused_count=0 after resolve, got %d", lecs[0].ConfusedCount)
	}

	if err := r.DeleteCourse(ctx, course.ID); err != nil {
		t.Fatalf("DeleteCourse: %v", err)
	}
	bms, err := r.ListBookmarks(ctx, lec.ID)
	if err != nil || len(bms) != 0 {
		t.Fatalf("expected cascade delete on bookmarks, got %+v err=%v", bms, err)
	}
}

func TestUsageSummaryAndIncompleteJobs(t *testing.T) {
	ctx := context.Background()
	r := openTestRepo(t)

	_, err := r.RecordUsage(ctx, UsageLog{
		Provider: "deepseek", Model: "deepseek-chat", FeatureTag: "live_translate",
		CourseID: "c1", PromptTokens: 1000, CacheHitTokens: 800, CompletionTokens: 200,
		EstimatedCost: 0.0005, Currency: "USD", LatencyMS: 420,
	})
	if err != nil {
		t.Fatalf("RecordUsage deepseek: %v", err)
	}
	_, err = r.RecordUsage(ctx, UsageLog{
		Provider: "qwen", Model: "qwen-vl-plus", FeatureTag: "vision_ocr",
		CourseID: "c1", PromptTokens: 1500, CacheHitTokens: 0, CompletionTokens: 300,
		EstimatedCost: 0.0012, Currency: "USD", LatencyMS: 980,
	})
	if err != nil {
		t.Fatalf("RecordUsage qwen: %v", err)
	}

	summary, err := r.GetUsageSummary(ctx, "c1")
	if err != nil {
		t.Fatalf("GetUsageSummary: %v", err)
	}
	if summary.Today.Requests != 2 || summary.AllTime.PromptTokens != 2500 || summary.AllTime.CacheHitTokens != 800 {
		t.Fatalf("unexpected usage summary: %+v", summary.Today)
	}
	if len(summary.ByProvider) != 2 || len(summary.ByFeature) != 2 || len(summary.Recent) != 2 {
		t.Fatalf("expected 2 providers/features/recent, got %+v", summary)
	}

	job, err := r.CreateJob(ctx, "ppt_repair", "lec-1", 40)
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	if err := r.UpdateJob(ctx, job.ID, "running", 12, 40, `{"last_page":12}`, ""); err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}
	incomplete, err := r.ListIncompleteJobs(ctx)
	if err != nil || len(incomplete) != 1 || incomplete[0].ProgressCurrent != 12 {
		t.Fatalf("unexpected incomplete jobs: %+v err=%v", incomplete, err)
	}
}
