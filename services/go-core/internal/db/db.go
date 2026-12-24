package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	_ "embed"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"
)

//go:embed maintenance_v30.sql
var maintenanceSchema string

//go:embed knowledge_v29.sql
var knowledgeSchema string

//go:embed alignment_v28.sql
var alignmentSchema string

//go:embed captures_v27.sql
var capturesSchema string

//go:embed workflow_v22.sql
var workflowSchema string

//go:embed usage_v25.sql
var usageSchema string

//go:embed documents_v26.sql
var documentsSchema string

//go:embed jobs_v24.sql
var jobsSchema string

//go:embed golden_v23.sql
var goldenSchema string

//go:embed schema.sql
var initialSchema string

//go:embed embeddings_v5.sql
var embeddingSchema string

//go:embed deletion_v6.sql
var deletionSchema string

//go:embed repair_v7.sql
var repairSchema string

//go:embed transfer_v8.sql
var transferSchema string

//go:embed rsi_v9.sql
var rsiSchema string

//go:embed tutor_v10.sql
var tutorSchema string

//go:embed exam_variants_v11.sql
var examVariantsSchema string

//go:embed codeact_grading_v12.sql
var codeActGradingSchema string

//go:embed eval_provenance_v13.sql
var evalProvenanceSchema string

//go:embed tutor_skill_v14.sql
var tutorSkillSchema string

//go:embed tutor_self_assessment_v15.sql
var tutorSelfAssessmentSchema string

//go:embed embedding_passages_v16.sql
var embeddingPassagesSchema string

//go:embed document_pipeline_v17.sql
var documentPipelineSchema string

//go:embed embedding_generations_v18.sql
var embeddingGenerationsSchema string

//go:embed audio_retry_v19.sql
var audioRetrySchema string

//go:embed rag_accent_v20.sql
var ragAccentSchema string

//go:embed context_v21.sql
var contextSchema string

const currentSchemaVersion = 30

// CurrentSchemaVersion is the newest schema this build can open and migrate.
const CurrentSchemaVersion = currentSchemaVersion

const storeDriverName = "lecture-lens-sqlite"

func init() {
	storeDriver := &sqlite.Driver{}
	storeDriver.RegisterConnectionHook(configureConnection)
	sql.Register(storeDriverName, storeDriver)
}

func configureConnection(conn sqlite.ExecQuerierContext, _ string) error {
	for _, pragma := range []string{
		"PRAGMA busy_timeout = 5000",
		"PRAGMA foreign_keys = ON",
		"PRAGMA synchronous = NORMAL",
	} {
		if _, err := conn.ExecContext(context.Background(), pragma, nil); err != nil {
			return fmt.Errorf("apply pragma %q: %w", pragma, err)
		}
	}
	return nil
}

type Health struct {
	OK            bool   `json:"ok"`
	JournalMode   string `json:"journal_mode"`
	FTS5Enabled   bool   `json:"fts5_enabled"`
	SchemaVersion int    `json:"schema_version"`
}

type Store struct {
	db              *sql.DB
	writeMu         sync.Mutex
	memory          bool
	stopMaintenance context.CancelFunc
	maintenance     sync.WaitGroup
}

func Open(dbPath string) (*Store, error) {
	dsn, memory, err := storeDSN(dbPath)
	if err != nil {
		return nil, err
	}
	if !memory && !strings.HasPrefix(dbPath, "file:") {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o750); err != nil {
			return nil, fmt.Errorf("create db directory: %w", err)
		}
	}

	sqlDB, err := sql.Open(storeDriverName, dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// SQLite WAL works best with bounded connections and serialized writers.
	sqlDB.SetMaxOpenConns(4)
	sqlDB.SetMaxIdleConns(2)

	store := &Store{db: sqlDB, memory: memory}
	if err := store.configureAndMigrate(context.Background()); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	if !memory {
		ctx, stop := context.WithCancel(context.Background())
		store.stopMaintenance = stop
		store.maintenance.Add(1)
		go store.maintainWAL(ctx)
	}
	return store, nil
}

func storeDSN(dbPath string) (string, bool, error) {
	base, query, _ := strings.Cut(dbPath, "?")
	if base != ":memory:" && !strings.HasPrefix(base, "file:") {
		return dbPath, false, nil
	}
	params, err := url.ParseQuery(query)
	if err != nil {
		return "", false, fmt.Errorf("parse SQLite options: %w", err)
	}
	path, _ := url.PathUnescape(strings.TrimPrefix(base, "file:"))
	memory := path == ":memory:" || params.Get("mode") == "memory"
	if !memory || (strings.HasPrefix(base, "file:") && params.Get("cache") == "shared") {
		return dbPath, memory, nil
	}

	// Private memory stores need one shared backing database for their own pooled
	// connections. A unique name keeps different Store instances isolated.
	params.Set("mode", "memory")
	params.Set("cache", "shared")
	return "file:lecture-lens-" + rand.Text() + "?" + params.Encode(), true, nil
}

func applyAdditiveMigrations(ctx context.Context, conn *sql.Conn) error {
	migrations := []struct {
		table  string
		column string
		ddl    string
	}{
		{"transcript_segments", "off_slide", `ALTER TABLE transcript_segments ADD COLUMN off_slide INTEGER NOT NULL DEFAULT 0`},
		{"lectures", "summary_structured", `ALTER TABLE lectures ADD COLUMN summary_structured TEXT NOT NULL DEFAULT '{}'`},
		{"lectures", "summary_job_id", `ALTER TABLE lectures ADD COLUMN summary_job_id TEXT NOT NULL DEFAULT ''`},
		{"lectures", "summary_revision", `ALTER TABLE lectures ADD COLUMN summary_revision INTEGER NOT NULL DEFAULT 0`},
		{"audio_chunks", "capture_id", `ALTER TABLE audio_chunks ADD COLUMN capture_id TEXT NOT NULL DEFAULT ''`},
		{"audio_chunks", "audio_local_only", `ALTER TABLE audio_chunks ADD COLUMN audio_local_only INTEGER NOT NULL DEFAULT 0`},
		{"transcript_segments", "import_id", `ALTER TABLE transcript_segments ADD COLUMN import_id TEXT NOT NULL DEFAULT ''`},
		{"api_usage_logs", "attempt_id", `ALTER TABLE api_usage_logs ADD COLUMN attempt_id TEXT`},
		{"api_usage_logs", "capability", `ALTER TABLE api_usage_logs ADD COLUMN capability TEXT NOT NULL DEFAULT 'unknown'`},
		{"api_usage_logs", "request_kind", `ALTER TABLE api_usage_logs ADD COLUMN request_kind TEXT NOT NULL DEFAULT 'unknown'`},
		{"api_usage_logs", "is_probe", `ALTER TABLE api_usage_logs ADD COLUMN is_probe INTEGER NOT NULL DEFAULT 0`},
		{"api_usage_logs", "usage_source", `ALTER TABLE api_usage_logs ADD COLUMN usage_source TEXT NOT NULL DEFAULT 'unknown'`},
		{"api_usage_logs", "price_status", `ALTER TABLE api_usage_logs ADD COLUMN price_status TEXT NOT NULL DEFAULT 'unknown'`},
		{"api_usage_logs", "rate_source", `ALTER TABLE api_usage_logs ADD COLUMN rate_source TEXT NOT NULL DEFAULT 'unknown'`},
		{"api_usage_logs", "rate_version", `ALTER TABLE api_usage_logs ADD COLUMN rate_version TEXT NOT NULL DEFAULT 'unknown'`},
		{"documents", "revision", `ALTER TABLE documents ADD COLUMN revision INTEGER NOT NULL DEFAULT 1`},
		{"documents", "is_active", `ALTER TABLE documents ADD COLUMN is_active INTEGER NOT NULL DEFAULT 1`},
		{"documents", "replace_document_id", `ALTER TABLE documents ADD COLUMN replace_document_id TEXT NOT NULL DEFAULT ''`},
		{"documents", "page_from", `ALTER TABLE documents ADD COLUMN page_from INTEGER NOT NULL DEFAULT 1`},
		{"documents", "page_to", `ALTER TABLE documents ADD COLUMN page_to INTEGER NOT NULL DEFAULT 0`},
		{"documents", "quote_id", `ALTER TABLE documents ADD COLUMN quote_id TEXT NOT NULL DEFAULT ''`},
		{"documents", "ocr_selection", `ALTER TABLE documents ADD COLUMN ocr_selection TEXT NOT NULL DEFAULT ''`},
		{"documents", "ocr_approval", `ALTER TABLE documents ADD COLUMN ocr_approval TEXT NOT NULL DEFAULT ''`},
		{"documents", "quoted_micros", `ALTER TABLE documents ADD COLUMN quoted_micros INTEGER NOT NULL DEFAULT 0`},
		{"documents", "extraction_revision", `ALTER TABLE documents ADD COLUMN extraction_revision INTEGER NOT NULL DEFAULT 0`},
		{"documents", "extraction_source", `ALTER TABLE documents ADD COLUMN extraction_source TEXT NOT NULL DEFAULT ''`},
		{"document_pages", "clean_text", `ALTER TABLE document_pages ADD COLUMN clean_text TEXT NOT NULL DEFAULT ''`},
		{"document_pages", "slide_title", `ALTER TABLE document_pages ADD COLUMN slide_title TEXT NOT NULL DEFAULT ''`},
		{"document_pages", "is_overlay_frame", `ALTER TABLE document_pages ADD COLUMN is_overlay_frame INTEGER NOT NULL DEFAULT 0`},
		{"document_pages", "representative_page_no", `ALTER TABLE document_pages ADD COLUMN representative_page_no INTEGER NOT NULL DEFAULT 0`},
		{"snapshots", "processing_status", `ALTER TABLE snapshots ADD COLUMN processing_status TEXT NOT NULL DEFAULT 'saved'`},
		{"snapshots", "revision", `ALTER TABLE snapshots ADD COLUMN revision INTEGER NOT NULL DEFAULT 1`},
		{"snapshots", "job_id", `ALTER TABLE snapshots ADD COLUMN job_id TEXT NOT NULL DEFAULT ''`},
		{"snapshots", "error_code", `ALTER TABLE snapshots ADD COLUMN error_code TEXT NOT NULL DEFAULT ''`},
		{"jobs", "generation", `ALTER TABLE jobs ADD COLUMN generation INTEGER NOT NULL DEFAULT 0`},
		{"jobs", "lease_until_ms", `ALTER TABLE jobs ADD COLUMN lease_until_ms INTEGER NOT NULL DEFAULT 0`},
		{"jobs", "retry_at_ms", `ALTER TABLE jobs ADD COLUMN retry_at_ms INTEGER NOT NULL DEFAULT 0`},
		{"jobs", "attempts", `ALTER TABLE jobs ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0`},
		{"jobs", "input_revision", `ALTER TABLE jobs ADD COLUMN input_revision TEXT NOT NULL DEFAULT ''`},
		{"jobs", "dedupe_key", `ALTER TABLE jobs ADD COLUMN dedupe_key TEXT`},
		{"jobs", "parameters_json", `ALTER TABLE jobs ADD COLUMN parameters_json TEXT NOT NULL DEFAULT '{}'`},
		{"jobs", "result_ref", `ALTER TABLE jobs ADD COLUMN result_ref TEXT NOT NULL DEFAULT ''`},
		{"jobs", "pause_reason", `ALTER TABLE jobs ADD COLUMN pause_reason TEXT NOT NULL DEFAULT ''`},
		{"courses", "skill_id", `ALTER TABLE courses ADD COLUMN skill_id TEXT NOT NULL DEFAULT 'general-academic'`},
		{"courses", "canvas_course_id", `ALTER TABLE courses ADD COLUMN canvas_course_id TEXT NOT NULL DEFAULT ''`},
		{"courses", "canvas_origin", `ALTER TABLE courses ADD COLUMN canvas_origin TEXT NOT NULL DEFAULT ''`},
		{"courses", "canvas_synced_at", `ALTER TABLE courses ADD COLUMN canvas_synced_at TEXT NOT NULL DEFAULT ''`},
		{"topic_mastery", "fsrs_stability", `ALTER TABLE topic_mastery ADD COLUMN fsrs_stability REAL NOT NULL DEFAULT 1.5`},
		{"topic_mastery", "fsrs_difficulty", `ALTER TABLE topic_mastery ADD COLUMN fsrs_difficulty REAL NOT NULL DEFAULT 5.0`},
		{"topic_mastery", "fsrs_lapses", `ALTER TABLE topic_mastery ADD COLUMN fsrs_lapses INTEGER NOT NULL DEFAULT 0`},
		{"topic_mastery", "next_review_at", `ALTER TABLE topic_mastery ADD COLUMN next_review_at TEXT NOT NULL DEFAULT ''`},
		{"topic_mastery", "retrievability", `ALTER TABLE topic_mastery ADD COLUMN retrievability REAL NOT NULL DEFAULT 0.9`},
		// 2 preserves the old default for unfinished chunks without rerunning historical translations.
		{"audio_chunks", "translation_pending", `ALTER TABLE audio_chunks ADD COLUMN translation_pending INTEGER NOT NULL DEFAULT 2`},
		{"audio_chunks", "asr_attempts", `ALTER TABLE audio_chunks ADD COLUMN asr_attempts INTEGER NOT NULL DEFAULT 0`},
		{"audio_chunks", "asr_retry_at_ms", `ALTER TABLE audio_chunks ADD COLUMN asr_retry_at_ms INTEGER NOT NULL DEFAULT 0`},
	}
	for _, m := range migrations {
		exists, err := columnExists(ctx, conn, m.table, m.column)
		if err != nil {
			return err
		}
		if !exists {
			if _, err := conn.ExecContext(ctx, m.ddl); err != nil {
				return fmt.Errorf("alter %s.%s: %w", m.table, m.column, err)
			}
		}
	}
	return nil
}

func columnExists(ctx context.Context, conn *sql.Conn, table, column string) (bool, error) {
	rows, err := conn.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s);", table))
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
	return s.WriteTxGuarded(ctx, fn, nil)
}

// WriteTxGuarded allows a caller to serialize the commit with an external state change.
func (s *Store) WriteTxGuarded(ctx context.Context, fn func(tx *sql.Tx) error, guard func(commit func() error) error) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return writeTransaction(ctx, s.db.BeginTx, fn, guard)
}

// WriteDurableTx synchronizes the WAL commit before callers release their durable input copy.
func (s *Store) WriteDurableTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	return s.WriteDurableTxGuarded(ctx, fn, nil)
}

// WriteDurableTxGuarded synchronizes the commit and allows the caller to verify
// external credentials immediately before publishing derived results.
func (s *Store) WriteDurableTxGuarded(ctx context.Context, fn func(tx *sql.Tx) error, guard func(func() error) error) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.withDurableConnection(ctx, func(conn *sql.Conn) error {
		return writeTransaction(ctx, conn.BeginTx, fn, guard)
	})
}

func (s *Store) withDurableConnection(ctx context.Context, fn func(*sql.Conn) error) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var previous int
	if err := conn.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&previous); err != nil {
		return err
	}
	if previous != 2 && previous != 3 {
		if _, err := conn.ExecContext(ctx, `PRAGMA synchronous = FULL`); err != nil {
			return err
		}
		defer func() {
			restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer cancel()
			if _, err := conn.ExecContext(restoreCtx, fmt.Sprintf(`PRAGMA synchronous = %d`, previous)); err != nil {
				// Drop a connection whose normal synchronous setting could not be restored.
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			}
		}()
	}
	return fn(conn)
}

func writeTransaction(ctx context.Context, begin func(context.Context, *sql.TxOptions) (*sql.Tx, error), fn func(*sql.Tx) error, guard func(commit func() error) error) error {
	tx, err := begin(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	if guard != nil {
		return guard(tx.Commit)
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
	h.OK = h.SchemaVersion == currentSchemaVersion && h.FTS5Enabled
	return h
}

func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	if s.stopMaintenance != nil {
		s.stopMaintenance()
		s.maintenance.Wait()
	}
	if !s.memory {
		_, _ = s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
	}
	return s.db.Close()
}
