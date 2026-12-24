package db

import (
	"path/filepath"
	"testing"
)

func TestJobMigrationFromV23(t *testing.T) {
	path := filepath.Join(t.TempDir(), "job.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.DB().Exec(`DELETE FROM schema_migrations WHERE version>=24;
 DROP INDEX IF EXISTS jobs_active_dedupe;
 DROP INDEX IF EXISTS jobs_due;
 ALTER TABLE jobs DROP COLUMN lease_until_ms;
ALTER TABLE jobs DROP COLUMN retry_at_ms;
ALTER TABLE jobs DROP COLUMN attempts;
ALTER TABLE jobs DROP COLUMN input_revision;
ALTER TABLE jobs DROP COLUMN dedupe_key;
ALTER TABLE jobs DROP COLUMN parameters_json;
ALTER TABLE jobs DROP COLUMN result_ref;
ALTER TABLE jobs DROP COLUMN pause_reason;
 INSERT INTO jobs(id,job_type,target_id,state,progress_current,checkpoint_json,created_at,updated_at)
 VALUES('legacy','unknown','target','running',7,'{"page":7}','old','old')`)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	for range 2 {
		s, err = Open(path)
		if err != nil {
			t.Fatal(err)
		}
		var state, checkpoint string
		var progress, lease int
		err = s.DB().QueryRow("SELECT state,progress_current,checkpoint_json,lease_until_ms FROM jobs WHERE id='legacy'").Scan(&state, &progress, &checkpoint, &lease)
		if err != nil || state != "paused" || lease != 0 || progress != 7 || checkpoint != "{\"page\":7}" {
			t.Fatal(state, progress, checkpoint, err)
		}
		s.Close()
	}
}
