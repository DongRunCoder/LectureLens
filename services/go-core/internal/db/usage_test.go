package db

import (
	"path/filepath"
	"testing"
)

func TestUsageV24PreservesHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.DB().Exec(`DELETE FROM schema_migrations WHERE version>=25;
 DROP INDEX IF EXISTS usage_attempt;
 ALTER TABLE api_usage_logs DROP COLUMN attempt_id;
 INSERT INTO api_usage_logs(id,provider,model,feature_tag,estimated_cost,currency,created_at) VALUES('old','old','x','qa',0.125,'USD','2024-01-01T00:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	for range 2 {
		s, err = Open(path)
		if err != nil {
			t.Fatal(err)
		}
		var n int
		err = s.DB().QueryRow(`SELECT COUNT(*) FROM api_usage_logs WHERE id='old' AND attempt_id IS NULL AND estimated_cost=0.125 AND currency='USD' AND usage_source='unknown'`).Scan(&n)
		if err != nil || n != 1 {
			t.Fatal(n, err)
		}
		s.Close()
	}
}
