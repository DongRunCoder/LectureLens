package db

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"modernc.org/sqlite"
)

func TestOpenRefusesFutureSchemaBeforeChangingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "future.db")
	connection, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := connection.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL);
		INSERT INTO schema_migrations VALUES (?, 'now');
		CREATE TABLE future_data (content TEXT);
		INSERT INTO future_data VALUES ('Keep the only copy');`, CurrentSchemaVersion+1); err != nil {
		t.Fatal(err)
	}
	if err := connection.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	store, openErr := Open(path)
	if openErr == nil {
		_ = store.Close()
		t.Error("an older build opened a future database for writing")
	} else if !errors.Is(openErr, ErrUnsupportedSchema) {
		t.Errorf("expected a schema compatibility error: %v", openErr)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("opening the future database changed database bytes")
	}
}

func createLegacyV12(t *testing.T, path, extraSQL string) {
	t.Helper()
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.Exec(initialSchema + embeddingSchema + deletionSchema + repairSchema + transferSchema +
		rsiSchema + tutorSchema + examVariantsSchema + codeActGradingSchema + `
		INSERT INTO schema_migrations VALUES (5,'now'),(6,'now'),(7,'now'),(8,'now'),(9,'now'),(10,'now'),(11,'now'),(12,'now');
		INSERT INTO courses (id, code, title, created_at, updated_at) VALUES ('course', 'ORIGINAL', 'Legacy data', 'now', 'now');
	` + extraSQL)
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLateMigrationFailureRollsBackEarlierSchemaChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-v12.db")
	createLegacyV12(t, path, `CREATE INDEX knowledge_embedding_passages ON courses (code);`)
	if store, err := Open(path); err == nil {
		_ = store.Close()
		t.Fatal("expected the conflicting index to stop the final migration")
	}
	assertLegacyAfterFailedUpgrade(t, path, `DROP INDEX knowledge_embedding_passages`)
}

func assertLegacyAfterFailedUpgrade(t *testing.T, path, removeBlockerSQL string) {
	t.Helper()
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	var title string
	var version, addedColumns int
	err = legacy.QueryRow(`SELECT title, (SELECT MAX(version) FROM schema_migrations),
		(SELECT COUNT(*) FROM pragma_table_info('eval_runs') WHERE name = 'provenance_json')
		FROM courses WHERE id = 'course'`).Scan(&title, &version, &addedColumns)
	if err != nil || title != "Legacy data" || version != 12 || addedColumns != 0 {
		t.Errorf("failed upgrade changed legacy data or schema: title=%q version=%d addedColumns=%d err=%v", title, version, addedColumns, err)
	}
	if _, err := legacy.Exec(removeBlockerSQL); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	if health := upgraded.HealthCheck(context.Background()); !health.OK || health.SchemaVersion != CurrentSchemaVersion {
		t.Fatalf("retry after removing the failed migration's blocker: %+v", health)
	}
	if err := upgraded.DB().QueryRow(`SELECT title FROM courses WHERE id = 'course'`).Scan(&title); err != nil || title != "Legacy data" {
		t.Fatalf("successful retry lost legacy data: title=%q err=%v", title, err)
	}
}

func TestInterruptedUpgradeKeepsLegacyDB(t *testing.T) {
	const subprocessPath = "LECTURE_LENS_TEST_INTERRUPTED_MIGRATION_PATH"
	if path := os.Getenv(subprocessPath); path != "" {
		if err := sqlite.RegisterScalarFunction("pause_migration", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
			fmt.Fprintln(os.Stdout, "pending-migration")
			time.Sleep(time.Minute)
			return nil, nil
		}); err != nil {
			t.Fatal(err)
		}
		raw, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer raw.Close()
		store := &Store{db: raw}
		if err := store.withDurableConnection(context.Background(), func(conn *sql.Conn) error {
			return migrateSchema(context.Background(), conn)
		}); err != nil {
			t.Fatal(err)
		}
		t.Fatal("migration process survived the interruption")
	}

	path := filepath.Join(t.TempDir(), "interrupted-v12.db")
	createLegacyV12(t, path, `PRAGMA journal_mode = WAL;
		CREATE TRIGGER wait_before_last_migration BEFORE INSERT ON schema_migrations
		WHEN NEW.version = 16 BEGIN SELECT pause_migration(); END;`)
	child := exec.Command(os.Args[0], "-test.run=^TestInterruptedUpgradeKeepsLegacyDB$")
	child.Env = append(os.Environ(), subprocessPath+"="+path)
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	child.Stderr = os.Stderr
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if child.ProcessState == nil {
			_ = child.Process.Kill()
			_ = child.Wait()
		}
	})
	ready := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		ready <- line
	}()
	select {
	case line := <-ready:
		if line != "pending-migration\n" {
			t.Fatalf("process never reached the final schema step: %q", line)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for migration to reach the interruption point")
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if _, ok := child.Wait().(*exec.ExitError); !ok {
		t.Fatal("expected the migration process to be killed")
	}
	assertLegacyAfterFailedUpgrade(t, path, `DROP TRIGGER wait_before_last_migration`)
}

func TestInspectSchemaSeesUncheckpointedWALAndLeavesMissingPathAlone(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "期末资料 space#%.db")
	if _, err := InspectSchema(ctx, path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected an absent database, got %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("schema inspection created a file: %v", err)
	}
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.DB().Exec(`PRAGMA wal_autocheckpoint = 0; PRAGMA wal_checkpoint(TRUNCATE);
		INSERT INTO schema_migrations VALUES (?, 'now');`, CurrentSchemaVersion+1); err != nil {
		t.Fatal(err)
	}
	wal, err := os.Stat(path + "-wal")
	if err != nil || wal.Size() == 0 {
		t.Fatalf("expected committed, uncheckpointed schema information in the WAL: %v", err)
	}
	version, err := InspectSchema(ctx, path)
	if err != nil || version != CurrentSchemaVersion+1 {
		t.Fatalf("inspection missed committed WAL content: version=%d err=%v", version, err)
	}
	if !errors.Is(CheckSchemaCompatibility(version), ErrUnsupportedSchema) {
		t.Fatal("expected to reject the newer schema")
	}
}

func TestConcurrentFirstOpenUsesOneSchemaUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "first-open.db")
	start := make(chan struct{})
	results := make(chan error, 5)
	for range cap(results) {
		go func() {
			<-start
			store, err := Open(path)
			if err == nil {
				if health := store.HealthCheck(context.Background()); !health.OK || health.JournalMode != "wal" {
					err = fmt.Errorf("concurrent first open returned an unusable database: %+v", health)
				}
				err = errors.Join(err, store.Close())
			}
			results <- err
		}()
	}
	close(start)
	for range cap(results) {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
}
