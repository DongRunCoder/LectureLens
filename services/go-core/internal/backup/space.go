package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// A pre-upgrade ZIP and the VACUUM INTO scratch file live beside the workspace.
// Estimate both before creating either. Never assume that media will compress.
func upgradeSpace(ctx context.Context, dir string) (uint64, error) {
	var required uint64 = 16 << 20
	for _, name := range []string{databaseName, databaseName + "-wal"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if name != databaseName && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		required += uint64(info.Size()) * 2
	}
	err := walkMedia(ctx, dir, func(name, path string) error {
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		required += uint64(info.Size()) + 4096 + uint64(2*len(name))
		return nil
	})
	return required + required/50, err
}

func checkUpgradeSpace(ctx context.Context, dir string, free func(string) (uint64, error)) error {
	required, err := upgradeSpace(ctx, dir)
	if err != nil {
		return err
	}
	available, err := free(filepath.Dir(dir))
	if err != nil {
		return err
	}
	if available < required {
		return fmt.Errorf("升级快照所需空间约 %d MiB，当前可用 %d MiB", (required+(1<<20)-1)>>20, available>>20)
	}
	return nil
}

// AvailableBytes reports free space for the current user on a workspace volume.
func AvailableBytes(dir string) (uint64, error) { return diskAvailable(dir) }
