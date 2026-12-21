package server

import (
	"context"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"testing"
)

func TestVerifiedAccentFeedsNextClass(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := New(Dependencies{Store: store, DataDir: t.TempDir(), Token: "test"})
	r := s.deps.Repo
	c, _ := r.CreateCourse(ctx, "A", "Title", "")
	_, err = store.DB().Exec("INSERT INTO lectures(id,course_id,title,created_at,updated_at) VALUES('l',?,'lecture','a','a')", c.ID)
	if err != nil {
		t.Fatal(err)
	}
	check := func(active bool) {
		t.Helper()
		g, err := r.ASRGlossary(ctx, c.ID)
		if err != nil || active != (len(bailianHotwords(g)) == 1) || active != (glossaryCorrection(g)("The I can value matters.") == "The Eigenvalue matters.") {
			t.Fatal(g, err)
		}
	}
	for i, id := range []string{"a", "b"} {
		_, err = store.DB().Exec("INSERT INTO transcript_segments(id,lecture_id,seq_index,start_ms,end_ms,raw_text,created_at) VALUES(?,'l',?,0,5000,'The I can value matters.','a')", id, i)
		if err != nil {
			t.Fatal(err)
		}
		if err = r.ApplySegmentRepair(ctx, id, "", "The Eigenvalue matters.", "", "", .9); err != nil {
			t.Fatal(err)
		}
		check(false)
		for range 2 {
			if err = r.VerifySegmentRepair(ctx, id, 1); err != nil {
				t.Fatal(err)
			}
		}
		check(i == 1)
	}
	got, err := s.deps.RSI.Accents(ctx, c.ID)
	if err != nil || len(got) != 1 || got[0].Frequency != 2 {
		t.Fatal(got, err)
	}
	if len(s.deps.RAG.LocalQueryAliases(ctx, c.ID, "I can value")) == 0 {
		t.Fatal("missing aliases")
	}
	if err := s.deps.RSI.DecideAccent(ctx, got[0].ID, got[0].Revision, 0, true); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := s.deps.RSI.DecideAccent(ctx, got[0].ID, got[0].Revision, 0, false); err == nil {
		t.Fatal("stale approval allowed")
	}
	if err := s.deps.RSI.DecideAccent(ctx, got[0].ID, got[0].Revision+1, got[0].Revision, true); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err = r.RevertSegmentRepair(ctx, "b", 1); err != nil {
		t.Fatal(err)
	}
	check(false)
}
