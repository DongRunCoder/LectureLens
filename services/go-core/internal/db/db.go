package db

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var initialSchema string

const currentSchemaVersion = 4

type Health struct {
	OK            bool   `json:"ok"`
	JournalMode   string `json:"journal_mode"`
	FTS5Enabled   bool   `json:"fts5_enabled"`
	SchemaVersion int    `json:"schema_version"`
}

type Store struct {
	db      *sql.DB
	writeMu sync.Mutex
	path    string
}

func Open(dbPath string) (*Store, error) {
	dsn := dbPath
	if dbPath != ":memory:" && !strings.HasPrefix(dbPath, "file:") {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o750); err != nil {
			return nil, fmt.Errorf("create db directory: %w", err)
		}
		dsn = dbPath
	}

	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// SQLite WAL works best with bounded connections and serialized writers.
	sqlDB.SetMaxOpenConns(4)
	sqlDB.SetMaxIdleConns(2)

	store := &Store{db: sqlDB, path: dbPath}
	if err := store.configureAndMigrate(context.Background()); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return store, nil
}

func (s *Store) configureAndMigrate(ctx context.Context) error {
	pragmas := []string{
		"PRAGMA foreign_keys = ON;",
		"PRAGMA busy_timeout = 5000;",
		"PRAGMA synchronous = NORMAL;",
	}
	if s.path != ":memory:" {
		pragmas = append([]string{"PRAGMA journal_mode = WAL;"}, pragmas...)
	}
	for _, stmt := range pragmas {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply pragma %q: %w", stmt, err)
		}
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if _, err := s.db.ExecContext(ctx, initialSchema); err != nil {
		return fmt.Errorf("apply initial schema: %w", err)
	}
	if err := s.applyAdditiveMigrations(ctx); err != nil {
		return fmt.Errorf("apply additive migrations: %w", err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO schema_migrations (version, applied_at) VALUES (?, ?)`,
		currentSchemaVersion,
		now,
	); err != nil {
		return fmt.Errorf("record schema version: %w", err)
	}
	return nil
}

func (s *Store) applyAdditiveMigrations(ctx context.Context) error {
	migrations := []struct {
		table  string
		column string
		ddl    string
	}{
		{"courses", "skill_id", `ALTER TABLE courses ADD COLUMN skill_id TEXT NOT NULL DEFAULT 'general-academic'`},
		{"courses", "canvas_course_id", `ALTER TABLE courses ADD COLUMN canvas_course_id TEXT NOT NULL DEFAULT ''`},
		{"courses", "canvas_synced_at", `ALTER TABLE courses ADD COLUMN canvas_synced_at TEXT NOT NULL DEFAULT ''`},
		{"topic_mastery", "fsrs_stability", `ALTER TABLE topic_mastery ADD COLUMN fsrs_stability REAL NOT NULL DEFAULT 1.5`},
		{"topic_mastery", "fsrs_difficulty", `ALTER TABLE topic_mastery ADD COLUMN fsrs_difficulty REAL NOT NULL DEFAULT 5.0`},
		{"topic_mastery", "fsrs_lapses", `ALTER TABLE topic_mastery ADD COLUMN fsrs_lapses INTEGER NOT NULL DEFAULT 0`},
		{"topic_mastery", "next_review_at", `ALTER TABLE topic_mastery ADD COLUMN next_review_at TEXT NOT NULL DEFAULT ''`},
		{"topic_mastery", "retrievability", `ALTER TABLE topic_mastery ADD COLUMN retrievability REAL NOT NULL DEFAULT 0.9`},
	}
	for _, m := range migrations {
		exists, err := s.columnExists(ctx, m.table, m.column)
		if err != nil {
			return err
		}
		if !exists {
			if _, err := s.db.ExecContext(ctx, m.ddl); err != nil {
				return fmt.Errorf("alter %s.%s: %w", m.table, m.column, err)
			}
		}
	}
	return nil
}

func (s *Store) columnExists(ctx context.Context, table, column string) (bool, error) {
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s);", table))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(name, column) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) WriteTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (s *Store) HealthCheck(ctx context.Context) Health {
	h := Health{}
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode;").Scan(&h.JournalMode); err != nil {
		return h
	}
	if err := s.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM schema_migrations;").Scan(&h.SchemaVersion); err != nil {
		return h
	}
	var dummy int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM transcript_fts;").Scan(&dummy); err == nil {
		h.FTS5Enabled = true
	}
	h.OK = h.SchemaVersion >= currentSchemaVersion && h.FTS5Enabled
	return h
}

func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	if s.path != ":memory:" {
		_, _ = s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
	}
	return s.db.Close()
}
