package backup

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/fsatomic"
)

type restoreJournal struct {
	Version  int    `json:"version"`
	Stage    string `json:"stage"`
	Previous string `json:"previous"`
}

func restoreJournalPath(dataDir string) string { return dataDir + ".restore-journal" }

func uniqueDataSibling(dataDir, purpose string) string {
	return dataDir + "." + purpose + "-" + time.Now().UTC().Format("20060102T150405Z") + "-" + rand.Text()
}

func sameFilesystemPath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func validRestoreChild(name, prefix string) bool {
	suffix, ok := strings.CutPrefix(name, prefix)
	if !ok || suffix == "" || !filepath.IsLocal(name) || filepath.Base(name) != name {
		return false
	}
	for _, char := range suffix {
		if !(char == '-' || char >= 'A' && char <= 'Z' || char >= 'a' && char <= 'z' || char >= '0' && char <= '9') {
			return false
		}
	}
	return true
}

func beginRestore(dataDir, stage, previous string) error {
	pending, err := HasInterruptedRestore(dataDir)
	if err != nil {
		return err
	}
	if pending {
		return errors.New("检测到尚未完成的资料恢复")
	}
	state := restoreJournal{Version: 1, Stage: filepath.Base(stage), Previous: filepath.Base(previous)}
	file, err := os.CreateTemp(filepath.Dir(dataDir), ".lecture-lens-restore-journal-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := json.NewEncoder(file).Encode(state); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return fsatomic.Move(file.Name(), restoreJournalPath(dataDir), false)
}

func finishRestore(dataDir string) error {
	err := os.Remove(restoreJournalPath(dataDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func directoryExists(name string) (bool, error) {
	info, err := os.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("资料恢复路径不是普通目录: %s", name)
	}
	return true, nil
}

func recoverRestoreJournal(dataDir string, info os.FileInfo) error {
	if !info.Mode().IsRegular() || info.Size() > 64*1024 {
		return errors.New("资料恢复记录无效，已保留现场数据")
	}
	contents, err := os.ReadFile(restoreJournalPath(dataDir))
	if err != nil {
		return err
	}
	var state restoreJournal
	if err := json.Unmarshal(contents, &state); err != nil || state.Version != 1 ||
		!validRestoreChild(state.Stage, ".lecture-lens-restore-") ||
		!validRestoreChild(state.Previous, filepath.Base(dataDir)+".before-restore-") {
		return errors.New("资料恢复记录无效，已保留现场数据")
	}
	stage := filepath.Join(filepath.Dir(dataDir), state.Stage)
	previous := filepath.Join(filepath.Dir(dataDir), state.Previous)
	staged, err := directoryExists(stage)
	if err != nil {
		return err
	}
	retained, err := directoryExists(previous)
	if err != nil {
		return err
	}
	live, err := directoryExists(dataDir)
	if err != nil {
		return err
	}
	if live && retained && staged {
		return errors.New("资料恢复记录与目录状态不一致，已保留现场数据")
	}
	// If publication did not leave a live directory, move the original back.
	// Otherwise a missing stage means publication completed and both copies stay.
	if !live && retained {
		if err := fsatomic.Move(previous, dataDir, false); err != nil {
			return err
		}
	}
	if staged {
		if err := os.RemoveAll(stage); err != nil {
			return err
		}
	}
	return finishRestore(dataDir)
}

// Never take model files from an incoming archive. Copy only regular files
// from the current installation into the stage before moving either directory.
// Thus the existing journal can roll both data and models back together.
type modelInventory struct {
	count            int
	bytes, allocated uint64
}

func localModels(ctx context.Context, live, stage string) (modelInventory, error) {
	var m modelInventory
	root := filepath.Join(live, "models")
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		return m, nil
	} else if err != nil {
		return m, err
	}
	err := filepath.WalkDir(root, func(name string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if name == root || !info.Mode().IsRegular() {
			return errors.New("本机模型目录包含非普通文件，已停止恢复并保留原工作区")
		}
		rel, err := filepath.Rel(live, name)
		if err != nil || !filepath.IsLocal(rel) {
			return errors.New("本机模型路径无效")
		}
		if uint64(info.Size()) > 1<<59 || m.allocated > 1<<59 {
			return errors.New("本机模型目录过大")
		}
		m.count++
		m.bytes += uint64(info.Size())
		m.allocated += uint64(info.Size()) + 4096
		if stage == "" {
			return nil
		}
		input, err := os.Open(name)
		if err != nil {
			return err
		}
		defer input.Close()
		current, err := input.Stat()
		if err != nil || !os.SameFile(info, current) {
			return errors.New("本机模型已发生变化")
		}
		return writeFile(filepath.Join(stage, rel), input)
	})
	return m, err
}
