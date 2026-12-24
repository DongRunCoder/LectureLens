package db

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLectureEmbeddingCleanupPlan(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "plan.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var id, p, k int
	var detail string
	err = st.DB().QueryRow(`EXPLAIN QUERY PLAN DELETE FROM knowledge_embeddings WHERE source_type='transcript' AND lecture_id=? AND EXISTS (SELECT 1 FROM json_each(segment_ids) WHERE value=?)`, "l", "s").Scan(&id, &p, &k, &detail)
	if err != nil || !strings.Contains(detail, "idx_embeddings_lecture") || !strings.Contains(detail, "lecture_id=?") {
		t.Fatal(detail, err)
	}
	t.Log(detail)
}

func TestPassiveDuringLongRead(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "wal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	read, err := st.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Rollback()
	var count int
	if err = read.QueryRow("SELECT count(*) FROM courses").Scan(&count); err != nil {
		t.Fatal(err)
	}
	insert := func(id string) {
		t.Helper()
		if _, err = st.DB().ExecContext(ctx, "INSERT INTO courses(id,code,title,created_at,updated_at) VALUES(?,'c','c','','')", id); err != nil {
			t.Fatal(err)
		}
	}
	insert("one")
	if ok, err := st.passiveCheckpoint(ctx); err != nil || ok {
		t.Fatalf("reader should keep WAL frames %v %v", ok, err)
	}
	insert("two")
	if err := read.Rollback(); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.passiveCheckpoint(ctx); err != nil || !ok {
		t.Fatalf("idle checkpoint %v %v", ok, err)
	}
	st.writeMu.Lock()
	ok, err := st.passiveCheckpoint(ctx)
	st.writeMu.Unlock()
	if err != nil || ok {
		t.Fatalf("busy writer %v %v", ok, err)
	}
}
