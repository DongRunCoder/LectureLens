package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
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

func TestStoreMigratesLegacyV2ToV3(t *testing.T) {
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
	if !h.OK || h.SchemaVersion != 4 {
		t.Fatalf("expected schema v4 healthy, got %+v", h)
	}
	var skillID string
	if err := store.DB().QueryRow(`SELECT skill_id FROM courses WHERE id = 'c1'`).Scan(&skillID); err != nil {
		t.Fatalf("query migrated skill_id failed: %v", err)
	}
	if skillID != "general-academic" {
		t.Fatalf("expected default skill_id general-academic, got %q", skillID)
	}
}
