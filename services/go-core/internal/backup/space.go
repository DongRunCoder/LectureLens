package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// The archive and scratch DB need not live on the same volume. Include
// file headers and allocation padding, never bank on compression savings.
type footprint struct{ database, media uint64 }

func (f *footprint) add(name string, size uint64) error {
	overhead := uint64(4096 + 2*len(name))
	// Reserve headroom for scratch copies, migrations and journals. ZIP64
	// lengths are untrusted, reject impossible totals before doing arithmetic.
	const ceiling = 1 << 59
	if size > ceiling || f.database+f.media+size+overhead > ceiling {
		return errors.New("备份大小超出支持范围")
	}
	if name == databaseName || name == databaseName+"-wal" {
		f.database += size + overhead
	} else {
		f.media += size + overhead
	}
	return nil
}
func workspaceSize(ctx context.Context, dir string) (footprint, error) {
	var f footprint
	measure := func(name, file string) error {
		info, err := os.Lstat(file)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("备份仅支持普通文件")
		}
		return f.add(name, uint64(info.Size()))
	}
	for _, name := range []string{databaseName, databaseName + "-wal"} {
		if err := measure(name, filepath.Join(dir, name)); err != nil && (name == databaseName || !errors.Is(err, os.ErrNotExist)) {
			return f, err
		}
	}
	err := walkMedia(ctx, dir, measure)
	return f, err
}
func padded(n uint64) uint64 { return n + n/50 + (16 << 20) }
func upgradeSpace(ctx context.Context, dir string) (uint64, error) {
	f, err := workspaceSize(ctx, dir)
	// Archive stays beside the live DB during the schema transaction.
	return padded(f.media + 4*f.database), err
}
func requireSpace(dir string, n uint64, free func(string) (uint64, error)) error {
	available, err := free(dir)
	if err != nil {
		return err
	}
	if available < n {
		return fmt.Errorf("%s 所需空间约 %d MiB，当前可用 %d MiB", dir, (n+(1<<20)-1)>>20, available>>20)
	}
	return nil
}
func (f footprint) checkBackup(work, out string, free func(string) (uint64, error)) (uint64, error) {
	scratch, archive := padded(f.database), padded(f.media+f.database)
	if sameFilesystemPath(work, out) {
		return scratch + archive, requireSpace(work, scratch+archive, free)
	}
	if err := requireSpace(work, scratch, free); err != nil {
		return 0, err
	}
	return scratch + archive, requireSpace(out, archive, free)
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
