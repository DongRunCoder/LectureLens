package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestStoreMigratesSkillAndEvalColumnsWithOlderMarkers(t *testing.T) {
	for _, columns := range []string{"missing", "already_present"} {
		t.Run(columns, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "legacy-eval-skill.db")
			original, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = original.Close() })
			if _, err := original.DB().ExecContext(ctx, `
				INSERT INTO courses (id, code, title, created_at, updated_at) VALUES ('c', 'C', 'Course', 'now', 'now');
				INSERT INTO tutor_sessions (id, course_id, topic, created_at, updated_at, skill_snapshot_json)
					VALUES ('tutor', 'c', 'Original topic', 'now', 'now', '{"id":"original-skill"}');
				INSERT INTO tutor_messages (id, session_id, role, content, created_at)
					VALUES ('reply', 'tutor', 'assistant', 'Old reply', 'now');
				INSERT INTO eval_runs (id, suite_name, mode, created_at, provenance_json)
					VALUES ('eval', 'Original suite', 'offline', 'now', '{"fixture":"old"}');
				DELETE FROM schema_migrations WHERE version >= 13;
			`); err != nil {
				t.Fatal(err)
			}
			wantSnapshot, wantProvenance := `{"id":"original-skill"}`, `{"fixture":"old"}`
			if columns == "missing" {
				if _, err := original.DB().ExecContext(ctx, `
					ALTER TABLE tutor_sessions DROP COLUMN skill_snapshot_json;
					ALTER TABLE eval_runs DROP COLUMN provenance_json;
				`); err != nil {
					t.Fatal(err)
				}
				wantSnapshot, wantProvenance = "", "{}"
			}
			if err := original.Close(); err != nil {
				t.Fatal(err)
			}
			type openResult struct {
				store *Store
				err   error
			}
			start := make(chan struct{})
			results := make(chan openResult, 2)
			for range cap(results) {
				go func() {
					<-start
					store, err := Open(path)
					results <- openResult{store: store, err: err}
				}()
			}
			close(start)
			var migrated *Store
			for range cap(results) {
				result := <-results
				if result.err != nil {
					t.Errorf("concurrent reopen: %v", result.err)
					continue
				}
				migrated = result.store
				t.Cleanup(func() { _ = result.store.Close() })
			}
			if t.Failed() {
				return
			}
			var snapshot, provenance, topic, reply string
			err = migrated.DB().QueryRowContext(ctx, `
				SELECT craft.skill_snapshot_json, craft.topic, tutor_messages.content,
					(SELECT provenance_json FROM eval_runs WHERE id = 'eval')
				FROM tutor_sessions craft JOIN tutor_messages ON tutor_messages.session_id = craft.id
				WHERE craft.id = 'tutor'
			`).Scan(&snapshot, &topic, &reply, &provenance)
			if err != nil || snapshot != wantSnapshot || provenance != wantProvenance || topic != "Original topic" || reply != "Old reply" {
				t.Fatalf("migration changed saved data: snapshot=%q provenance=%q topic=%q reply=%q error=%v", snapshot, provenance, topic, reply, err)
			}
			if health := migrated.HealthCheck(ctx); !health.OK || health.SchemaVersion != CurrentSchemaVersion {
				t.Fatalf("database did not reach current schema: %+v", health)
			}
		})
	}
}
