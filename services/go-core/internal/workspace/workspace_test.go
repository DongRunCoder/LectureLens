package workspace

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/backup"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
)

func TestOpenBacksUpLegacyWorkspaceBeforeMigrating(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "data")
	filename := filepath.Join(dir, databaseName)
	store, err := db.Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`
		DROP INDEX audio_chunks_asr_queue;
		ALTER TABLE audio_chunks DROP COLUMN asr_attempts;
		ALTER TABLE audio_chunks DROP COLUMN asr_retry_at_ms;
		DELETE FROM schema_migrations WHERE version >= 19`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(dir, "recording-pending", "pending.json")
	if err := os.MkdirAll(filepath.Dir(pending), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pending, []byte("recording fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	report, err := Check(ctx, dir, true)
	if err != nil || report.SchemaVersion != 18 || !report.PendingUpgrade {
		t.Fatalf("preflight = %+v, %v", report, err)
	}
	legacyLease, err := backup.LockDataDir(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, err = Open(ctx, dir)
	legacyLease()
	if err == nil {
		t.Fatal("migration proceeded while another program held the workspace")
	}
	store, release, report, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	defer store.Close()
	if report.BackupPath == "" || report.SchemaVersion != db.CurrentSchemaVersion || report.PendingUpgrade ||
		store.HealthCheck(ctx).SchemaVersion != db.CurrentSchemaVersion {
		t.Fatalf("migration = %+v", report)
	}
	if _, err := os.Stat(report.BackupPath); err != nil {
		t.Fatal(err)
	}
	if _, err := backup.LockDataDir(dir, true); err == nil {
		t.Fatal("maintenance acquired a live workspace")
	}
	store2, release2, reopened, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release2()
	defer store2.Close()
	if reopened.BackupPath != "" {
		t.Fatalf("current workspace was backed up again: %+v", reopened)
	}
}

func TestCheckDoesNotCreateAnUnusedProfile(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "never-opened")
	dir := filepath.Join(parent, "data")
	for _, recover := range []bool{false, true} {
		report, err := Check(context.Background(), dir, recover)
		if err != nil || report.PendingUpgrade || report.SchemaVersion != 0 {
			t.Fatalf("check = %+v, %v", report, err)
		}
	}
	if _, err := os.Stat(parent); !os.IsNotExist(err) {
		t.Fatalf("unused profile exists: %v", err)
	}
	if err := filepath.WalkDir(filepath.Dir(parent), func(path string, file fs.DirEntry, err error) error {
		if err == nil && path != filepath.Dir(parent) {
			t.Errorf("check created %s", path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
