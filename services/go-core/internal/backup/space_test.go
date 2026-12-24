package backup

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUpgradeSpaceIncludesScratchArchiveAndMedia(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{databaseName, databaseName + "-wal", "docs/lecture"} {
		if err := os.WriteFile(filepath.Join(dir, path), make([]byte, 4096), 0600); err != nil {
			t.Fatal(err)
		}
	}
	required, err := upgradeSpace(t.Context(), dir)
	if err != nil || required < 5*4096 {
		t.Fatal(required, err)
	}
	if err := checkUpgradeSpace(t.Context(), dir, func(string) (uint64, error) { return required - 1, nil }); err == nil {
		t.Fatal("accepted low disk")
	}
	if err := checkUpgradeSpace(t.Context(), dir, func(string) (uint64, error) { return required, nil }); err != nil {
		t.Fatal(err)
	}
}
