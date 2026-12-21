package workspace

import (
	"archive/zip"
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
)

func TestV20UpgradePreservesDataAndRollsBackAllThreeSteps(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "data")
	file := filepath.Join(dir, databaseName)
	s, err := db.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.DB().Exec(`DROP TABLE agent_traces;
 DROP TABLE workflow_steps;DROP TABLE workflow_runs;
 DROP TABLE eval_golden_cases;
 ALTER TABLE eval_runs DROP COLUMN trajectory_scores_json;
 DELETE FROM schema_migrations WHERE version>20;
 INSERT INTO eval_runs(id,suite_name,mode,created_at) VALUES('legacy','preserved','offline','now');
 CREATE TRIGGER stop_v23 BEFORE INSERT ON schema_migrations WHEN NEW.version=23
 BEGIN SELECT RAISE(ABORT,'injected v23 failure'); END;`)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if bad, release, _, err := Open(ctx, dir); err == nil {
		bad.Close()
		release()
		t.Fatal("migration should fail")
	}
	raw, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	var count, version int
	err = raw.QueryRow(`SELECT (SELECT MAX(version) FROM schema_migrations),count(*) FROM sqlite_schema WHERE name IN ('workflow_runs','agent_traces','workflow_steps','eval_golden_cases')`).Scan(&version, &count)
	if err != nil || version != 20 || count != 0 {
		t.Fatal(version, count, err)
	}
	if _, err = raw.Exec("DROP TRIGGER stop_v23"); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	s, release, report, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	defer s.Close()
	if err = s.DB().QueryRow(`SELECT count(*) FROM eval_runs WHERE suite_name='preserved' AND trajectory_scores_json='{}'`).Scan(&count); err != nil || count != 1 || report.SchemaVersion != db.CurrentSchemaVersion {
		t.Fatal(err, report, count)
	}
	archive, err := zip.OpenReader(report.BackupPath)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	f, err := archive.Open(databaseName)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := filepath.Join(t.TempDir(), "snapshot.db")
	if err = os.WriteFile(snapshot, data, 0600); err != nil {
		t.Fatal(err)
	}
	if v, err := db.InspectSchema(ctx, snapshot); err != nil || v != 20 {
		t.Fatal("expected v20 ZIP", v, err)
	}
}
