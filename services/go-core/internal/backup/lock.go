package backup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/dongruncoder/lecture-lens/go-core/internal/fsatomic"
)

// LockDataDir coordinates the desktop service, stdio clients and offline maintenance.
// The lock lives beside the data directory so it survives a restore's directory swap.
func LockDataDir(dataDir string, exclusive bool) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(dataDir), 0o750); err != nil {
		return nil, err
	}
	lockDir, err := filepath.EvalSymlinks(dataDir)
	if errors.Is(err, os.ErrNotExist) {
		if _, statErr := os.Lstat(dataDir); !errors.Is(statErr, os.ErrNotExist) {
			return nil, err
		}
		parent, parentErr := filepath.EvalSymlinks(filepath.Dir(dataDir))
		if parentErr != nil {
			return nil, parentErr
		}
		lockDir = filepath.Join(parent, filepath.Base(dataDir))
	} else if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockDir+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f, exclusive); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("数据目录正在使用。请关闭连接此目录的其他 LectureLens 或 MCP 进程后重试: %w", err)
	}
	return func() { _ = f.Close() }, nil
}

func previousPath(dataDir string) string { return dataDir + ".restore-previous" }

func HasInterruptedRestore(dataDir string) (bool, error) {
	for _, name := range []string{restoreJournalPath(dataDir), previousPath(dataDir)} {
		if _, err := os.Lstat(name); err == nil {
			return true, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}

// RecoverInterruptedRestore must be called with the exclusive directory lock.
func RecoverInterruptedRestore(dataDir string) error {
	if info, err := os.Lstat(restoreJournalPath(dataDir)); err == nil {
		return recoverRestoreJournal(dataDir, info)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Finish a cutover made by a version that used a fixed recovery directory.
	previous := previousPath(dataDir)
	if info, err := os.Lstat(previous); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	} else if !info.IsDir() {
		return errors.New("恢复中断时保留的路径不是普通数据目录")
	}
	_, err := os.Lstat(dataDir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fsatomic.Move(previous, dataDir, false)
	case err != nil:
		return err
	default:
		return fsatomic.Move(previous, uniqueDataSibling(dataDir, "before-restore"), false)
	}
}

// LockForService reserves the directory for an ordinary service or stdio session.
func LockForService(dataDir string) (func(), error) {
	for {
		unlock, err := LockDataDir(dataDir, false)
		if err != nil {
			return nil, err
		}
		pending, err := HasInterruptedRestore(dataDir)
		if err == nil && !pending {
			return unlock, nil
		}
		unlock()
		if err != nil {
			return nil, err
		}
		exclusive, err := LockDataDir(dataDir, true)
		if err != nil {
			return nil, err
		}
		err = RecoverInterruptedRestore(dataDir)
		exclusive()
		if err != nil {
			return nil, err
		}
	}
}
