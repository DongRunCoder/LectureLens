package rag

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestStructuredPassages(t *testing.T) {
	for _, block := range []string{"A | B\n--- | ---\n" + strings.Repeat("x | y\n", 46) + "z | y", "$$a =\n" + strings.Repeat("b+", 45) + "c$$", "\x60\x60\x60go\n" + strings.Repeat("x := 1\n", 13) + "\x60\x60\x60", "| A | B |\n|---|---|\n" + strings.Repeat("| x | y |\n", 8) + "| z | y |"} {
		text := "# Matrix\n" + strings.Repeat("Definitions. ", 23) + "\n" + block + "\n" + strings.Repeat("More information. ", 24)
		parts := splitEmbeddingPassages(text, 360)
		found := false
		for _, p := range parts {
			if !strings.HasPrefix(p, "# Matrix\n") || len([]rune(p)) > 360 {
				t.Fatalf("missing contextual prefix or too large: %q", p)
			}
			found = found || strings.Contains(p, block)
		}
		if !found {
			t.Fatalf("split protected block: %q", parts)
		}
	}
	table := "Column A | Column B\n--- | ---\n" + strings.Repeat("x | y\n", 20) + "z | y"
	if parts := splitEmbeddingPassages(table+"\n\n"+strings.Repeat("tail ", 20), 90); parts[0] != table {
		t.Fatalf("split a Markdown table at the page start: %q", parts)
	}
	p := splitEmbeddingPassages(strings.Repeat("长", 700), 360)
	if len(p) != 3 || len([]rune(p[2])) != 88 {
		t.Fatal("expected 15 percent overlap", p)
	}
}
func TestTranscriptWindowsRespectPageTimeAndGuard(t *testing.T) {
	e, _, cid := embeddingTestCourse(t)
	ctx := context.Background()
	db := e.store.DB()
	_, err := db.Exec("INSERT INTO lectures(id,course_id,title,created_at,updated_at) VALUES('l',?,'lecture','a','a')", cid)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		_, err = db.Exec("INSERT INTO transcript_segments(id,lecture_id,seq_index,start_ms,end_ms,raw_text,created_at) VALUES(?,'l',?,?,?,?,'a')", fmt.Sprintf("s%d", i), i, 20000*i, 20000*(i+1), fmt.Sprintf("lesson %d.", i))
		if err != nil {
			t.Fatal(err)
		}
	}
	cs, err := collectCourseCandidates(ctx, db, cid)
	if err != nil || len(cs) != 2 || cs[0].EndMS != 60000 || cs[1].TimestampMS != 60000 || !json.Valid([]byte(cs[1].SegmentIDs)) {
		t.Fatalf("%+v %v", cs, err)
	}
	srv := embeddingTestServer(t, func(x []string) [][]float32 { return repeatEmbedding(len(x), []float32{1, 0}) })
	if r, err := e.IndexCourse(ctx, cid, "key", srv.URL, "test"); err != nil || r.EmbeddedNew != 2 {
		t.Fatal(r, err)
	}
	res, err := e.HybridSearch(ctx, cid, "unrelated", 5, SearchOptions{EmbeddingKey: "key", EmbeddingBaseURL: srv.URL, EmbeddingModel: "test"})
	if err != nil || len(res.Hits) != 2 || res.Hits[0].EndMS == 0 || !strings.Contains(res.Hits[0].Snippet, "lesson 1") {
		t.Fatal(res, err)
	}
	// A new boundary retires the old second window even though none of its
	// own segments changed.
	if _, err := db.Exec("DELETE FROM transcript_segments WHERE id='s0'"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.IndexCourse(ctx, cid, "key", srv.URL, "test"); err != nil || countEmbeddings(t, e, cid) != 2 {
		t.Fatal("obsolete window after regrouping", err)
	}
	if _, err = db.Exec("UPDATE transcript_segments SET raw_text='changed' WHERE id='s2'"); err != nil {
		t.Fatal(err)
	}
	if countEmbeddings(t, e, cid) != 1 {
		t.Fatal("non-leading segment failed to invalidate window")
	}
}
