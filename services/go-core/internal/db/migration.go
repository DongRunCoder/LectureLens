package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modernc.org/sqlite"
)

// ErrUnsupportedSchema identifies a schema outside this build's supported range.
var ErrUnsupportedSchema = errors.New("unsupported LectureLens database schema")

// CheckSchemaCompatibility accepts databases that this build can open or upgrade.
func CheckSchemaCompatibility(version int) error {
	if version < 0 || version > CurrentSchemaVersion {
		return fmt.Errorf("%w: found version %d, this build supports versions 0 through %d", ErrUnsupportedSchema, version, CurrentSchemaVersion)
	}
	return nil
}

// InspectSchema reads the migration ledger, including committed WAL content, without
// creating or migrating a database. The returned version may be unsupported by this build.
func InspectSchema(ctx context.Context, dbPath string) (int, error) {
	info, err := os.Stat(dbPath)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, errors.New("database path is not a regular file")
	}
	absolute, err := filepath.Abs(dbPath)
	if err != nil {
		return 0, err
	}
	filename := filepath.ToSlash(absolute)
	if !strings.HasPrefix(filename, "/") {
		filename = "/" + filename
	}
	uri := url.URL{Scheme: "file", Path: filename, RawQuery: "mode=ro&_pragma=busy_timeout%3D5000"}
	reader, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return 0, err
	}
	defer reader.Close()
	return schemaVersion(ctx, reader)
}

func schemaVersion(ctx context.Context, reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (int, error) {
	var objectType string
	err := reader.QueryRowContext(ctx, `SELECT type FROM sqlite_schema WHERE name = 'schema_migrations' COLLATE NOCASE`).Scan(&objectType)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("find migration ledger: %w", err)
	}
	if objectType != "table" {
		return 0, fmt.Errorf("migration ledger is a %s; expected a table", objectType)
	}
	var version int
	if err := reader.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&version); err != nil {
		return 0, fmt.Errorf("read migration ledger: %w", err)
	}
	return version, nil
}

func isSQLiteBusy(err error) bool {
	var se *sqlite.Error
	if errors.As(err, &se) {
		primary := se.Code() & 0xff
		return primary == 5 || primary == 6 // SQLITE_BUSY | SQLITE_LOCKED
	}
	return false
}

func (s *Store) configureAndMigrate(ctx context.Context) error {
	deadline := time.Now().Add(5 * time.Second)
	for attempt := 0; ; attempt++ {
		err := s.configureAndMigrateOnce(ctx)
		if err == nil {
			return nil
		}
		if !isSQLiteBusy(err) || time.Now().After(deadline) || ctx.Err() != nil {
			return err
		}
		wait := time.Duration(10+attempt*15) * time.Millisecond
		if wait > 150*time.Millisecond {
			wait = 150 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

func (s *Store) configureAndMigrateOnce(ctx context.Context) error {
	version, err := schemaVersion(ctx, s.db)
	if err != nil {
		return err
	}
	if err := CheckSchemaCompatibility(version); err != nil {
		return err
	}
	if version < CurrentSchemaVersion {
		if err := s.withDurableConnection(ctx, func(conn *sql.Conn) error {
			return migrateSchema(ctx, conn)
		}); err != nil {
			return err
		}
	}
	if !s.memory {
		var mode string
		if err := s.db.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode); err != nil {
			return fmt.Errorf("check SQLite journal mode: %w", err)
		}
		if !strings.EqualFold(mode, "wal") {
			if err := s.db.QueryRowContext(ctx, `PRAGMA journal_mode = WAL`).Scan(&mode); err != nil {
				return fmt.Errorf("enable SQLite WAL: %w", err)
			}
			if !strings.EqualFold(mode, "wal") {
				return fmt.Errorf("enable SQLite WAL: journal_mode remained %q", mode)
			}
		}
	}
	return nil
}

func migrateSchema(ctx context.Context, conn *sql.Conn) error {
	// Reserve the SQLite writer before rechecking the ledger. This prevents two
	// processes from independently deciding to apply the same ALTER or migration.
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return fmt.Errorf("begin schema migration: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer cancel()
			if _, err := conn.ExecContext(rollbackCtx, `ROLLBACK`); err != nil {
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			}
		}
	}()
	version, err := schemaVersion(ctx, conn)
	if err != nil {
		return err
	}
	if err := CheckSchemaCompatibility(version); err != nil {
		return err
	}
	if version < CurrentSchemaVersion {
		if err := applySchema(ctx, conn); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return fmt.Errorf("commit schema migration: %w", err)
	}
	committed = true
	return nil
}

type schemaStep struct {
	version       int
	ddl           string
	table, column string
}

func applySchema(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, initialSchema); err != nil {
		return fmt.Errorf("apply initial schema: %w", err)
	}
	if err := applyAdditiveMigrations(ctx, conn); err != nil {
		return fmt.Errorf("apply additive migrations: %w", err)
	}
	steps := []schemaStep{
		{version: 5, ddl: embeddingSchema},
		{version: 6, ddl: deletionSchema},
		{version: 7, ddl: repairSchema},
		{version: 8, ddl: transferSchema},
		{version: 9, ddl: rsiSchema},
		{version: 10, ddl: tutorSchema},
		{version: 11, ddl: examVariantsSchema},
		{version: 12, ddl: codeActGradingSchema},
		{version: 13, ddl: evalProvenanceSchema, table: "eval_runs", column: "provenance_json"},
		{version: 14, ddl: tutorSkillSchema, table: "tutor_sessions", column: "skill_snapshot_json"},
		{version: 15, ddl: tutorSelfAssessmentSchema, table: "tutor_session_completions", column: "self_assessment"},
		{version: 16, ddl: embeddingPassagesSchema},
		{version: 17, ddl: documentPipelineSchema},
		{version: 18, ddl: embeddingGenerationsSchema},
		{version: 19, ddl: audioRetrySchema},
		{version: 20, ddl: ragAccentSchema, table: "documents", column: "index_revision"},
		{version: 21, ddl: contextSchema},
		{version: 22, ddl: workflowSchema},
		{version: 23, ddl: goldenSchema, table: "eval_runs", column: "trajectory_scores_json"},
		{version: 24, ddl: jobsSchema},
		{version: 25, ddl: usageSchema},
		{version: 26, ddl: documentsSchema},
		{version: 27, ddl: capturesSchema},
		{version: 28, ddl: alignmentSchema},
		{version: 29, ddl: knowledgeSchema},
		{version: 30, ddl: maintenanceSchema},
	}
	appliedAt := time.Now().UTC().Format(time.RFC3339)
	for _, step := range steps {
		if err := applySchemaStep(ctx, conn, step, appliedAt); err != nil {
			return fmt.Errorf("apply schema v%d: %w", step.version, err)
		}
	}
	return nil
}

func applySchemaStep(ctx context.Context, conn *sql.Conn, step schemaStep, appliedAt string) error {
	result, err := conn.ExecContext(ctx, `INSERT OR IGNORE INTO schema_migrations (version, applied_at) VALUES (?, ?)`, step.version, appliedAt)
	if err != nil {
		return err
	}
	inserted, err := result.RowsAffected()
	if err != nil || inserted == 0 || step.ddl == "" {
		return err
	}
	if step.column != "" {
		exists, err := columnExists(ctx, conn, step.table, step.column)
		if err != nil || exists {
			return err
		}
	}
	_, err = conn.ExecContext(ctx, step.ddl)
	return err
}
