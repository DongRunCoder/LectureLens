package backup

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/fsatomic"
)

const (
	databaseName  = "lecture-lens.db"
	manifestName  = "manifest.json"
	formatVersion = 1
)

var mediaRoots = []string{"docs", "media", "snapshots", "skills", "recording-pending"}

type manifest struct {
	Version       int    `json:"version"`
	DataRoot      string `json:"data_root"`
	SchemaVersion *int   `json:"schema_version,omitempty"`
}

type Report struct {
	Path            string `json:"path"`
	PreviousPath    string `json:"previousPath,omitempty"`
	MissingFiles    int    `json:"missingFiles,omitempty"`
	SchemaVersion   int    `json:"schemaVersion,omitempty"`
	EstimatedBytes  uint64 `json:"estimatedBytes"`
	ModelsPreserved bool   `json:"modelsPreserved"`
	ModelFiles      int    `json:"modelFiles"`
	ModelBytes      uint64 `json:"modelBytes"`
}

// Create takes a standalone SQLite snapshot and includes the app-owned files.
// The caller holds the exclusive data-directory lock and has stopped the recording spool.
func Create(ctx context.Context, dataDir, destination string) (Report, error) {
	return create(ctx, dataDir, destination, nil)
}

// CreateUpgradeSnapshot publishes an independently restorable copy of the exact
// workspace about to be migrated. The caller holds the exclusive directory lock.
func CreateUpgradeSnapshot(ctx context.Context, dataDir string, version int) (Report, error) {
	if err := checkUpgradeSpace(ctx, dataDir, diskAvailable); err != nil {
		return Report{}, err
	}
	destination := uniqueDataSibling(dataDir, fmt.Sprintf("before-upgrade-v%d", version)) + ".zip"
	return create(ctx, dataDir, destination, &version)
}

func create(ctx context.Context, dataDir, destination string, expectedVersion *int) (Report, error) {
	destination, err := resolvedDestination(dataDir, destination)
	if err != nil {
		return Report{}, err
	}
	size, err := workspaceSize(ctx, dataDir)
	if err != nil {
		return Report{}, err
	}
	estimate, err := size.checkBackup(filepath.Dir(dataDir), filepath.Dir(destination), diskAvailable)
	if err != nil {
		return Report{}, err
	}
	scratch, err := os.MkdirTemp(filepath.Dir(dataDir), ".lecture-lens-backup-*")
	if err != nil {
		return Report{}, err
	}
	defer os.RemoveAll(scratch)
	database := filepath.Join(scratch, databaseName)
	if err := snapshotDatabase(ctx, filepath.Join(dataDir, databaseName), database); err != nil {
		return Report{}, err
	}
	version, missing, err := inspectDatabase(ctx, database, dataDir, dataDir, dataDir, false, expectedVersion)
	if err != nil {
		return Report{}, err
	}

	// Recheck after materializing scratch, including aliases, mounted volumes
	// and two different directories that share a single disk.
	if err := requireSpace(filepath.Dir(destination), padded(size.database+size.media), diskAvailable); err != nil {
		return Report{}, err
	}
	f, err := os.CreateTemp(filepath.Dir(destination), ".lecture-lens-backup-*.tmp")
	if err != nil {
		return Report{}, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	w := zip.NewWriter(f)
	entry, err := w.Create(manifestName)
	if err != nil {
		return Report{}, err
	}
	if err := json.NewEncoder(entry).Encode(manifest{Version: formatVersion, DataRoot: dataDir, SchemaVersion: &version}); err != nil {
		return Report{}, err
	}
	if err := archiveFile(w, databaseName, database); err != nil {
		return Report{}, err
	}
	if err := walkMedia(ctx, dataDir, func(name, file string) error {
		return archiveFile(w, name, file)
	}); err != nil {
		return Report{}, err
	}
	if err := w.Close(); err != nil {
		return Report{}, err
	}
	if err := f.Sync(); err != nil {
		return Report{}, err
	}
	if err := f.Close(); err != nil {
		return Report{}, err
	}
	if err := fsatomic.Move(f.Name(), destination, expectedVersion == nil); err != nil {
		return Report{}, err
	}
	return Report{Path: destination, EstimatedBytes: estimate, MissingFiles: missing, SchemaVersion: version}, nil
}

func resolvedDestination(dataDir, destination string) (string, error) {
	destination, err := filepath.Abs(destination)
	if err != nil {
		return "", err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(destination))
	if err != nil {
		return "", err
	}
	destination = filepath.Join(parent, filepath.Base(destination))
	realData, err := filepath.EvalSymlinks(dataDir)
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(realData, destination); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("请选择数据目录以外的备份位置")
	}
	return destination, nil
}

func archiveFile(w *zip.Writer, name, source string) error {
	r, err := openMediaFile(name, source)
	if err != nil {
		return err
	}
	defer r.Close()
	method := uint16(zip.Deflate)
	switch strings.ToLower(path.Ext(name)) {
	case ".pdf", ".pptx", ".docx", ".xlsx", ".zip", ".gz", ".flac", ".mp3", ".aac", ".m4a", ".ogg", ".opus", ".webm", ".mov", ".mkv", ".mp4", ".jpg", ".jpeg", ".webp", ".png", ".heic", ".heif":
		method = zip.Store
	}
	entry, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: method})
	if err != nil {
		return err
	}
	_, err = io.Copy(entry, r)
	return err
}

func walkMedia(ctx context.Context, dataDir string, visit func(name, file string) error) error {
	for _, root := range mediaRoots {
		if strings.EqualFold(root, "models") || strings.EqualFold(root, "cache") {
			continue
		}
		dir := filepath.Join(dataDir, root)
		if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if err := filepath.WalkDir(dir, func(file string, info fs.DirEntry, err error) error {
			if err != nil || info.IsDir() {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			name, err := filepath.Rel(dataDir, file)
			if err != nil {
				return err
			}
			return visit(filepath.ToSlash(name), file)
		}); err != nil {
			return err
		}
	}
	return nil
}

func openMediaFile(name, source string) (*os.File, error) {
	if !allowedEntry(name) {
		return nil, fmt.Errorf("无法备份此路径: %s", name)
	}
	info, err := os.Lstat(source)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("备份仅支持普通文件: %s", name)
	}
	return os.Open(source)
}

// Restore validates and stages a backup archive or a retained workspace without
// mutating the source. The displaced live directory remains available locally.
func Restore(ctx context.Context, dataDir, source string) (Report, error) {
	info, err := os.Lstat(source)
	if err != nil {
		return Report{}, err
	}
	if info.IsDir() {
		absSource, err := filepath.Abs(source)
		if err != nil {
			return Report{}, err
		}
		canonicalSource, err := filepath.EvalSymlinks(absSource)
		if err != nil {
			return Report{}, err
		}
		parent, err := filepath.EvalSymlinks(filepath.Dir(dataDir))
		if err != nil {
			return Report{}, err
		}
		if !validRestoreChild(filepath.Base(canonicalSource), filepath.Base(dataDir)+".before-restore-") ||
			!sameFilesystemPath(filepath.Dir(canonicalSource), parent) {
			return Report{}, errors.New("请选择此工作区保留的恢复前资料目录")
		}
		database := filepath.Join(canonicalSource, databaseName)
		version, err := db.InspectSchema(ctx, database)
		if err != nil {
			return Report{}, err
		}
		if err := db.CheckSchemaCompatibility(version); err != nil {
			return Report{}, err
		}
		size, err := workspaceSize(ctx, canonicalSource)
		if err != nil {
			return Report{}, err
		}
		return restoreWorkspace(ctx, dataDir, absSource, dataDir, &version, size, func(stage string) error {
			if err := snapshotDatabase(ctx, database, filepath.Join(stage, databaseName)); err != nil {
				return err
			}
			return walkMedia(ctx, canonicalSource, func(name, file string) error {
				r, err := openMediaFile(name, file)
				if err != nil {
					return err
				}
				defer r.Close()
				return writeFile(filepath.Join(stage, filepath.FromSlash(name)), r)
			})
		})
	}
	return restoreArchive(ctx, dataDir, source)
}

func restoreArchive(ctx context.Context, dataDir, source string) (Report, error) {
	r, err := zip.OpenReader(source)
	if err != nil {
		if r != nil {
			_ = r.Close()
		}
		return Report{}, fmt.Errorf("无法打开备份文件: %w", err)
	}
	defer r.Close()
	var size footprint
	entries := make(map[string]*zip.File, len(r.File))
	for _, f := range r.File {
		key := strings.ToLower(f.Name)
		if !allowedEntry(f.Name) || !f.Mode().IsRegular() || entries[key] != nil {
			return Report{}, fmt.Errorf("备份中包含无效或重复路径: %q", f.Name)
		}
		if err := size.add(f.Name, f.UncompressedSize64); err != nil {
			return Report{}, err
		}
		entries[key] = f
	}
	m, err := readManifest(entries[manifestName])
	if err != nil {
		return Report{}, err
	}
	if m.SchemaVersion != nil {
		if err := db.CheckSchemaCompatibility(*m.SchemaVersion); err != nil {
			return Report{}, err
		}
	}
	if entries[databaseName] == nil {
		return Report{}, errors.New("备份缺少数据库")
	}
	return restoreWorkspace(ctx, dataDir, source, m.DataRoot, m.SchemaVersion, size, func(stage string) error {
		for _, f := range entries {
			if f.Name == manifestName {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			rc, err := f.Open()
			if err != nil {
				return err
			}
			err = writeFile(filepath.Join(stage, filepath.FromSlash(f.Name)), rc)
			_ = rc.Close()
			if err != nil {
				return fmt.Errorf("无法校验或提取备份文件 %q: %w", f.Name, err)
			}
		}
		// The selected archive can be inside the directory about to move.
		return r.Close()
	})
}

func restoreWorkspace(ctx context.Context, dataDir, source, sourceRoot string, expectedVersion *int, size footprint, populate func(stage string) error) (report Report, restoreErr error) {
	if _, err := directoryExists(dataDir); err != nil {
		return Report{}, err
	}
	models, err := localModels(ctx, dataDir, "")
	if err != nil {
		return Report{}, err
	}
	// Retain the original workspace by rename. Staging must fit the full
	// uncompressed data, model copies and any upgrade journal.
	estimate := padded(size.media + 4*size.database + models.allocated)
	if err := requireSpace(filepath.Dir(dataDir), estimate, diskAvailable); err != nil {
		return Report{}, err
	}
	stage := filepath.Join(filepath.Dir(dataDir), ".lecture-lens-restore-"+rand.Text())
	previous := uniqueDataSibling(dataDir, "before-restore")
	if err := beginRestore(dataDir, stage, previous); err != nil {
		return Report{}, err
	}
	defer func() {
		if restoreErr != nil {
			restoreErr = errors.Join(restoreErr, RecoverInterruptedRestore(dataDir))
		}
	}()
	if err := os.Mkdir(stage, 0o700); err != nil {
		return Report{}, err
	}
	if err := populate(stage); err != nil {
		return Report{}, err
	}
	version, missing, err := inspectDatabase(ctx, filepath.Join(stage, databaseName), sourceRoot, dataDir, stage, true, expectedVersion)
	if err != nil {
		return Report{}, err
	}
	copied, err := localModels(ctx, dataDir, stage)
	if err != nil {
		return Report{}, err
	}
	if copied != models {
		return Report{}, errors.New("恢复过程中本地模型发生变化，已保留原工作区")
	}
	if err := preserveCredentials(dataDir, stage); err != nil {
		return Report{}, err
	}
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	report = Report{Path: source, EstimatedBytes: estimate, ModelsPreserved: models.count > 0, ModelFiles: models.count, ModelBytes: models.bytes, MissingFiles: missing, SchemaVersion: version}
	if err := fsatomic.Move(dataDir, previous, false); err == nil {
		report.PreviousPath = previous
	} else if !errors.Is(err, os.ErrNotExist) {
		return Report{}, err
	}
	if err := fsatomic.Move(stage, dataDir, false); err != nil {
		return Report{}, err
	}
	// Publication already completed. If a transient lock keeps the journal in
	// place, the next opener will retry cleanup without undoing the restore.
	_ = finishRestore(dataDir)
	return report, nil
}

func readManifest(f *zip.File) (manifest, error) {
	var m manifest
	if f == nil || f.UncompressedSize64 > 64*1024 {
		return m, errors.New("备份清单缺失或无效")
	}
	r, err := f.Open()
	if err != nil {
		return m, err
	}
	defer r.Close()
	contents, err := io.ReadAll(r)
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(contents, &m); err != nil || m.Version != formatVersion || !portableAbsolute(m.DataRoot) {
		return m, errors.New("备份格式不兼容或数据目录无效")
	}
	return m, nil
}

func allowedEntry(name string) bool {
	if name == manifestName || name == databaseName {
		return true
	}
	if path.Clean(name) != name || strings.ContainsAny(name, "\\:\x00") || !filepath.IsLocal(filepath.FromSlash(name)) {
		return false
	}
	root, file, _ := strings.Cut(name, "/")
	if strings.EqualFold(root, "models") || strings.EqualFold(root, "cache") {
		return false
	}
	if file == "" {
		return false
	}
	for _, component := range strings.Split(name, "/") {
		if strings.TrimRight(component, " .") != component {
			return false
		}
	}
	for _, allowed := range mediaRoots {
		if root == allowed {
			return true
		}
	}
	return false
}

func writeFile(destination string, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := io.Copy(f, r); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	return f.Close()
}

func preserveCredentials(dataDir, stage string) error {
	const name = "secrets.enc"
	current := filepath.Join(dataDir, name)
	info, err := os.Lstat(current)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("本机密钥文件的类型无效")
	}
	f, err := os.Open(current)
	if err != nil {
		return err
	}
	defer f.Close()
	return writeFile(filepath.Join(stage, name), f)
}
