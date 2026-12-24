package repo

import (
	"context"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"testing"
)

func TestChunkPrivacySurvivesProviderChange(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := New(store)
	_, err = store.DB().Exec(`INSERT INTO courses(id,code,title,created_at,updated_at) VALUES('c','A','A','a','a');
 INSERT INTO lectures(id,course_id,title,created_at,updated_at) VALUES('l','c','lecture','a','a')`)
	if err != nil {
		t.Fatal(err)
	}
	for _, start := range []int64{5000, 12000} {
		if err := r.SetLocalASR(ctx, "l", start, start == 5000); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		start, end int64
		private    bool
	}{{0, 5000, false}, {0, 5500, true}, {5000, 10000, true}, {10000, 15000, true}, {12000, 15000, false}} {
		got, err := r.LocalASROnly(ctx, "l", test.start, test.end)
		if err != nil || got != test.private {
			t.Fatal(test, got, err)
		}
	}
}

func TestCaptureSwitchCannotRelaxSavedAudio(t *testing.T) {
	r := openTestRepo(t)
	ctx := t.Context()
	c, _ := r.CreateCourse(ctx, "C", "Title", "")
	l, _ := r.CreateLecture(ctx, c.ID, "Lesson", "live")
	private := true
	rec, e := r.BeginCapture(ctx, l.ID, "one", &private, false)
	if e != nil || !rec.Local {
		t.Fatal(e, rec)
	}
	if e := r.SetLocalASR(ctx, l.ID, 3000, false); e != nil {
		t.Fatal(e)
	}
	chunk, err := r.UpsertAudioChunk(ctx, AudioChunk{LectureID: l.ID, SeqIndex: 1, CaptureID: "one", StartMS: 3000, EndMS: 6000, FilePath: "test.wav"})
	if err != nil || !chunk.AudioLocalOnly {
		t.Fatal(chunk, err)
	}
}
