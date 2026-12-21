package db

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStoreOpenWALAndFTS5(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "lecture-lens.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer store.Close()

	h := store.HealthCheck(context.Background())
	if !h.OK {
		t.Fatalf("expected healthy store, got %+v", h)
	}
	if h.JournalMode != "wal" {
		t.Fatalf("expected wal journal_mode, got %q", h.JournalMode)
	}
	if !h.FTS5Enabled {
		t.Fatalf("expected FTS5 enabled")
	}

	err = store.WriteTx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO transcript_fts (segment_id, lecture_id, raw_text, repaired_text, zh_translation) VALUES (?, ?, ?, ?, ?)`,
			"seg-1", "lec-1", "session metrics", "Hessian matrix", "海森矩阵")
		return err
	})
	if err != nil {
		t.Fatalf("FTS5 insert failed: %v", err)
	}

	var foundID string
	err = store.DB().QueryRow(`SELECT segment_id FROM transcript_fts WHERE transcript_fts MATCH 'Hessian'`).Scan(&foundID)
	if err != nil || foundID != "seg-1" {
		t.Fatalf("FTS5 match failed: id=%q err=%v", foundID, err)
	}

	// Reopen to verify idempotent migration and clean WAL checkpoint.
	if err := store.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	defer reopened.Close()
	if !reopened.HealthCheck(context.Background()).OK {
		t.Fatalf("reopened store not healthy")
	}
}

func TestStoreMigratesLegacyV2(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-v2.db")
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy sqlite: %v", err)
	}
	legacyDDL := `
CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL);
INSERT INTO schema_migrations (version, applied_at) VALUES (2, '2026-01-01T00:00:00Z');
CREATE TABLE courses (
  id TEXT PRIMARY KEY, code TEXT NOT NULL, title TEXT NOT NULL, term TEXT NOT NULL DEFAULT '',
  language_pair TEXT NOT NULL DEFAULT 'en-zh', syllabus_summary TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE TABLE topic_mastery (
  id TEXT PRIMARY KEY, course_id TEXT NOT NULL, topic TEXT NOT NULL,
  mastery_score REAL NOT NULL DEFAULT 0.45, status TEXT NOT NULL DEFAULT 'learning',
  manual_override TEXT NOT NULL DEFAULT '', attempts INTEGER NOT NULL DEFAULT 0,
  correct_count INTEGER NOT NULL DEFAULT 0, partial_count INTEGER NOT NULL DEFAULT 0,
  wrong_count INTEGER NOT NULL DEFAULT 0, consecutive_correct INTEGER NOT NULL DEFAULT 0,
  error_patterns_json TEXT NOT NULL DEFAULT '[]', last_practiced_at TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL, UNIQUE(course_id, topic)
);
INSERT INTO courses (id, code, title, created_at, updated_at) VALUES ('c1', 'CS320', 'Algorithms', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
`
	if _, err := rawDB.Exec(legacyDDL); err != nil {
		t.Fatalf("seed legacy v2 db: %v", err)
	}
	_ = rawDB.Close()

	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open migrated store failed: %v", err)
	}
	defer store.Close()

	h := store.HealthCheck(context.Background())
	if !h.OK || h.SchemaVersion != currentSchemaVersion {
		t.Fatalf("expected schema v%d healthy, got %+v", currentSchemaVersion, h)
	}
	var skillID string
	if err := store.DB().QueryRow(`SELECT skill_id FROM courses WHERE id = 'c1'`).Scan(&skillID); err != nil {
		t.Fatalf("query migrated skill_id failed: %v", err)
	}
	if skillID != "general-academic" {
		t.Fatalf("expected default skill_id general-academic, got %q", skillID)
	}
}

func TestStoreReplacesLegacyEmbeddingCacheOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-v4.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.Exec(initialSchema + `
		INSERT INTO schema_migrations (version, applied_at) VALUES (4, '2026-01-01');
		INSERT INTO courses (id, code, title, created_at, updated_at) VALUES ('course', 'C1', 'Course', '2026-01-01', '2026-01-01');
		INSERT INTO documents (id, course_id, doc_type, title, file_path, sha256, created_at)
		VALUES ('doc', 'course', 'slides', 'Original source', 'course.pdf', 'sha', '2026-01-01');
		INSERT INTO document_pages (id, document_id, page_no, raw_text) VALUES ('page', 'doc', 1, 'Keep this source text');
		CREATE TABLE knowledge_embeddings (id TEXT PRIMARY KEY, source_id TEXT, model TEXT, content_text TEXT);
		INSERT INTO knowledge_embeddings VALUES ('orphan', 'deleted-source', 'model', 'Old embedded source');
		INSERT INTO knowledge_embeddings VALUES ('legacy', 'page', 'model', 'Old embedding without provider provenance');
	`)
	_ = legacy.Close()
	if err != nil {
		t.Fatal(err)
	}
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var count int
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM knowledge_embeddings`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("legacy vectors survived migration: count=%d err=%v", count, err)
	}
	var contents string
	if err := store.DB().QueryRow(`SELECT raw_text FROM document_pages WHERE id = 'page'`).Scan(&contents); err != nil || contents != "Keep this source text" {
		t.Fatalf("migration changed source data: contents=%q err=%v", contents, err)
	}
	if _, err := store.DB().Exec(`INSERT INTO knowledge_embeddings
		(course_id, source_type, source_id, embedding_space, citation, content_text, content_sha256, model, dimensions, vector_blob, created_at)
		VALUES ('course', 'slide', 'page', 'cloud:new', '[Slide 1]', 'Original', 'hash', 'model', 1, X'0000803F', '2026-01-01')`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.DB().QueryRow(`SELECT COUNT(*) FROM knowledge_embeddings`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("reopening cleared the v5 cache: count=%d err=%v", count, err)
	}
}

func TestRepairMigrationClearsUnattributedApprovals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-v6.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.Exec(initialSchema + embeddingSchema + deletionSchema + `
		INSERT INTO schema_migrations (version, applied_at) VALUES (5, 'now'), (6, 'now');
		INSERT INTO courses (id, code, title, created_at, updated_at) VALUES ('course', 'C1', 'Course', 'now', 'now');
		INSERT INTO lectures (id, course_id, title, source_type, status, created_at, updated_at)
		VALUES ('lecture', 'course', 'Lecture', 'live', 'repaired', 'now', 'now');
		INSERT INTO transcript_segments (id, lecture_id, seq_index, start_ms, end_ms, raw_text, repaired_text, zh_translation,
		  repair_confidence, is_user_verified, created_at)
		VALUES ('segment', 'lecture', 0, 0, 3000, 'Original utterance', 'Unverified candidate', '候选翻译', 0.65, 1, 'now');
		INSERT INTO transcript_fts (segment_id, lecture_id, raw_text, repaired_text, zh_translation)
		VALUES ('segment', 'lecture', 'Original utterance', 'Unverified candidate', '候选翻译');
		INSERT INTO knowledge_embeddings
		(course_id, source_type, source_id, embedding_space, citation, content_text, content_sha256, model, dimensions, vector_blob, created_at)
		VALUES ('course', 'transcript', 'segment', 'cloud:test', '[录音]', 'Unverified candidate', 'hash', 'model', 1, X'0000803F', 'now');
	`)
	_ = legacy.Close()
	if err != nil {
		t.Fatal(err)
	}
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var raw, candidate, zh string
	var revision, verified int
	if err := store.DB().QueryRow(`SELECT raw_text, repaired_text, repair_zh_translation, repair_revision, is_user_verified
		FROM transcript_segments WHERE id = 'segment'`).Scan(&raw, &candidate, &zh, &revision, &verified); err != nil {
		t.Fatal(err)
	}
	if raw != "Original utterance" || candidate != "Unverified candidate" || zh != "候选翻译" || revision != 1 || verified != 0 {
		t.Fatalf("unexpected migration payload: %s %s %s %d %d", raw, candidate, zh, revision, verified)
	}
	var count int
	if err := store.DB().QueryRow(`SELECT (SELECT count(*) FROM transcript_fts WHERE transcript_fts MATCH 'Unverified') +
		(SELECT count(*) FROM knowledge_embeddings WHERE source_id = 'segment')`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("low-confidence legacy evidence still indexed: %d %v", count, err)
	}
}

func assertConnectionPragmas(t *testing.T, ctx context.Context, conn *sql.Conn, wantJournal string) {
	t.Helper()
	settings := []struct{ name, want string }{
		{"foreign_keys", "1"},
		{"busy_timeout", "5000"},
		{"synchronous", "1"},
		{"journal_mode", wantJournal},
	}
	for _, setting := range settings {
		var got string
		if err := conn.QueryRowContext(ctx, "PRAGMA "+setting.name).Scan(&got); err != nil || got != setting.want {
			t.Fatalf("PRAGMA %s on leased connection: got %q, want %q, err=%v", setting.name, got, setting.want, err)
		}
	}
}

func TestStoreInitializesConnectionsDuringConcurrentCourseDeletion(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	store, err := Open(filepath.Join(t.TempDir(), "pool.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.DB().ExecContext(ctx, `
		INSERT INTO courses (id, code, title, created_at, updated_at) VALUES
		  ('c1', 'C1', 'First', '', ''), ('c2', 'C2', 'Second', '', ''), ('keep', 'KEEP', 'Keep', '', '');
		INSERT INTO lectures (id, course_id, title, created_at, updated_at) VALUES
		  ('l1', 'c1', 'First lecture', '', ''), ('l2', 'c2', 'Second lecture', '', ''), ('l3', 'keep', 'Keep lecture', '', '');
		INSERT INTO transcript_segments (id, lecture_id, seq_index, start_ms, end_ms, raw_text, created_at) VALUES
		  ('s1', 'l1', 0, 0, 100, 'first', ''), ('s2', 'l2', 0, 0, 100, 'second', ''), ('s3', 'l3', 0, 0, 100, 'keep', '');
		INSERT INTO transcript_fts (segment_id, lecture_id, raw_text) VALUES
		  ('s1', 'l1', 'first'), ('s2', 'l2', 'second'), ('s3', 'l3', 'keep');
	`); err != nil {
		t.Fatal(err)
	}
	first, err := store.DB().Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := store.DB().Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	assertConnectionPragmas(t, ctx, first, "wal")
	assertConnectionPragmas(t, ctx, second, "wal")
	tx, err := first.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM courses WHERE id = 'c1'`); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		close(ready)
		_, err := second.ExecContext(ctx, `DELETE FROM courses WHERE id = 'c2'`)
		result <- err
	}()
	<-ready
	select {
	case err := <-result:
		t.Fatalf("second DELETE returned while the first transaction still held the write lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("second DELETE after writer released lock: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	remaining := []struct{ table, column, want string }{
		{"courses", "id", "keep"}, {"lectures", "id", "l3"},
		{"transcript_segments", "id", "s3"}, {"transcript_fts", "segment_id", "s3"},
	}
	for _, item := range remaining {
		var got string
		query := "SELECT COALESCE(group_concat(" + item.column + "), '') FROM " + item.table
		if err := second.QueryRowContext(ctx, query).Scan(&got); err != nil || got != item.want {
			t.Fatalf("%s after both deletions: got %q, want %q, err=%v", item.table, got, item.want, err)
		}
	}
}

func TestStoreKeepsFileURIOptionsAndMemoryConnectionScope(t *testing.T) {
	ctx := context.Background()
	filename := filepath.ToSlash(filepath.Join(t.TempDir(), "课程资料 1.db"))
	if !strings.HasPrefix(filename, "/") {
		filename = "/" + filename
	}
	uri := (&url.URL{Scheme: "file", Path: filename, RawQuery: "mode=rwc&_pragma=cache_size%28211%29"}).String()
	for _, tc := range []struct{ name, path, journal string }{
		{"file URI", uri, "wal"},
		{"private memory", ":memory:", "memory"},
		{"memory URI", "file:db-test-connection-scope?mode=memory&cache=shared", "memory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := Open(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			first, err := store.DB().Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer first.Close()
			second, err := store.DB().Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer second.Close()
			assertConnectionPragmas(t, ctx, second, tc.journal)
			var schemaVersion int
			if err := second.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&schemaVersion); err != nil || schemaVersion != CurrentSchemaVersion {
				t.Fatalf("database shared by this Store's connections: version=%d err=%v", schemaVersion, err)
			}
			if tc.journal == "wal" {
				var size int
				if err := second.QueryRowContext(ctx, "PRAGMA cache_size").Scan(&size); err != nil || size != 211 {
					t.Fatalf("file URI's independent pragma was lost: cache_size=%d err=%v", size, err)
				}
			}
		})
	}
	first, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if _, err := first.DB().ExecContext(ctx, `CREATE TABLE isolated_fixture (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	second, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	var count int
	if err := second.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE name = 'isolated_fixture'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("private memory Store leaked across Open calls: count=%d err=%v", count, err)
	}
}

func TestDurableTransactionUsesAndRestoresSynchronousModeOnItsConnection(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "durable.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	other, err := store.DB().Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	rolledBack := errors.New("intentional rollback")
	var modeDuring int
	err = store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&modeDuring); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO courses (id, code, title, created_at, updated_at) VALUES ('rollback', 'TEST', 'Test', '', '')`); err != nil {
			return err
		}
		return rolledBack
	})
	if !errors.Is(err, rolledBack) || modeDuring != 2 {
		t.Fatalf("durable transaction used synchronous=%d and returned %v", modeDuring, err)
	}
	assertConnectionPragmas(t, ctx, other, "wal")
	reused, err := store.DB().Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reused.Close()
	assertConnectionPragmas(t, ctx, reused, "wal")
	var count int
	if err := reused.QueryRowContext(ctx, `SELECT COUNT(*) FROM courses WHERE id = 'rollback'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed durable transaction left committed data: count=%d err=%v", count, err)
	}
}
