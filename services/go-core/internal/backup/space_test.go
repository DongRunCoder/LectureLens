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

func TestSeparateVolumesAndOversizedArchive(t *testing.T) {
	f := footprint{database: 10 << 20, media: 50 << 20}
	for _, low := range []string{"scratch", "destination", ""} {
		n, err := f.checkBackup("scratch", "destination", func(dir string) (uint64, error) {
			if dir == low {
				return 20 << 20, nil
			}
			return 100 << 20, nil
		})
		if (low == "") != (err == nil) || low == "" && n < 70<<20 {
			t.Fatal(low, n, err)
		}
	}
	if err := f.add("media/bad", ^uint64(0)); err == nil {
		t.Fatal("accepted size overflow")
	}
}
