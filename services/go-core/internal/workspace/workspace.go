// Package workspace coordinates opening, upgrading and restoring a local profile.
package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/dongruncoder/lecture-lens/go-core/internal/backup"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
)

const databaseName = "lecture-lens.db"

type Compatibility struct {
	SchemaVersion    int    `json:"schemaVersion"`
	MaxSchemaVersion int    `json:"maxSchemaVersion"`
	PendingUpgrade   bool   `json:"pendingUpgrade"`
	BackupPath       string `json:"backupPath,omitempty"`
}

func inspect(ctx context.Context, dir string) (Compatibility, error) {
	report := Compatibility{MaxSchemaVersion: db.CurrentSchemaVersion}
	version, err := db.InspectSchema(ctx, filepath.Join(dir, databaseName))
	if errors.Is(err, os.ErrNotExist) {
		return report, nil
	}
	if err != nil {
		return report, err
	}
	report.SchemaVersion = version
	report.PendingUpgrade = version < db.CurrentSchemaVersion
	return report, db.CheckSchemaCompatibility(version)
}

// Check preflights a Windows setup or binary rollback without migrating SQLite.
// Setup may finish recovery of an interrupted restore before it checks the profile.
func Check(ctx context.Context, dir string, recoverRestore bool) (Compatibility, error) {
	if _, err := os.Stat(filepath.Dir(dir)); errors.Is(err, os.ErrNotExist) {
		return Compatibility{MaxSchemaVersion: db.CurrentSchemaVersion}, nil
	} else if err != nil {
		return Compatibility{}, err
	}
	unlock, err := backup.LockDataDir(dir, true)
	if err != nil {
		return Compatibility{}, err
	}
	defer unlock()
	if recoverRestore {
		if err := backup.RecoverInterruptedRestore(dir); err != nil {
			return Compatibility{}, err
		}
	} else if pending, err := backup.HasInterruptedRestore(dir); err != nil {
		return Compatibility{}, err
	} else if pending {
		return Compatibility{}, errors.New("工作区恢复尚未完成，请先用当前版本恢复工作区")
	}
	return inspect(ctx, dir)
}

// Open holds a shared service lease after ensuring the schema is current. If an
// upgrade is needed, it checkpoints under the same exclusive lease as migration.
func Open(ctx context.Context, dir string) (*db.Store, func(), Compatibility, error) {
	var backupPath string
	for {
		if err := ctx.Err(); err != nil {
			return nil, nil, Compatibility{}, err
		}
		unlock, err := backup.LockForService(dir)
		if err != nil {
			return nil, nil, Compatibility{}, err
		}
		report, err := inspect(ctx, dir)
		if err != nil {
			unlock()
			return nil, nil, report, err
		}
		if report.SchemaVersion == db.CurrentSchemaVersion {
			store, err := db.Open(filepath.Join(dir, databaseName))
			if err != nil {
				unlock()
				return nil, nil, report, err
			}
			report.BackupPath = backupPath
			return store, unlock, report, nil
		}
		unlock()
		path, err := upgrade(ctx, dir)
		if path != "" {
			backupPath = path
		}
		if err != nil {
			return nil, nil, report, err
		}
		// Recheck under the shared lease in case another operation ran between
		// releasing the exclusive lease and acquiring the shared one.
	}
}

func upgrade(ctx context.Context, dir string) (string, error) {
	unlock, err := backup.LockDataDir(dir, true)
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := backup.RecoverInterruptedRestore(dir); err != nil {
		return "", err
	}
	report, err := inspect(ctx, dir)
	if err != nil || report.SchemaVersion == db.CurrentSchemaVersion {
		return "", err
	}
	var backupPath string
	if report.PendingUpgrade {
		snapshot, err := backup.CreateUpgradeSnapshot(ctx, dir, report.SchemaVersion)
		if err != nil {
			return "", fmt.Errorf("无法建立升级前备份，数据库未迁移: %w", err)
		}
		backupPath = snapshot.Path
	}
	store, err := db.Open(filepath.Join(dir, databaseName))
	if err != nil {
		return backupPath, fmt.Errorf("数据库迁移失败: %w", err)
	}
	return backupPath, store.Close()
}

func RunBackup(ctx context.Context, dir, destination, source string) (backup.Report, error) {
	unlock, err := backup.LockDataDir(dir, true)
	if err != nil {
		return backup.Report{}, err
	}
	defer unlock()
	if err := backup.RecoverInterruptedRestore(dir); err != nil {
		return backup.Report{}, err
	}
	if _, err := inspect(ctx, dir); err != nil {
		return backup.Report{}, err
	}
	if destination != "" {
		return backup.Create(ctx, dir, destination)
	}
	return backup.Restore(ctx, dir, source)
}
