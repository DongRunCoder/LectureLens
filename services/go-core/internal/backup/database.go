package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
)

func openSnapshot(filename string) (*sql.DB, error) {
	info, err := os.Lstat(filename)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("数据库不是普通文件")
	}
	p := filepath.ToSlash(filename)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	uri := url.URL{Scheme: "file", Path: p, RawQuery: "mode=ro&_pragma=busy_timeout%3D5000"}
	return sql.Open("sqlite", uri.String())
}

func snapshotDatabase(ctx context.Context, source, destination string) error {
	input, err := openSnapshot(source)
	if err != nil {
		return err
	}
	defer input.Close()
	if _, err := input.ExecContext(ctx, `VACUUM INTO ?`, destination); err != nil {
		return fmt.Errorf("生成 SQLite 一致性快照: %w", err)
	}
	return nil
}

type fileColumn struct {
	table, key, column, root string
	optional                 bool
}

var storedFileColumns = []fileColumn{
	{table: "documents", key: "id", column: "file_path", root: "docs"},
	{table: "media_imports", key: "id", column: "original_path", root: "media"},
	{table: "audio_chunks", key: "id", column: "file_path", root: "media"},
	{table: "snapshots", key: "id", column: "image_path", root: "snapshots"},
	{table: "pending_file_deletions", key: "file_path", column: "file_path", optional: true},
}

func verifyDatabase(ctx context.Context, filename string, expectedVersion *int) (int, error) {
	version, err := db.InspectSchema(ctx, filename)
	if err != nil {
		return 0, fmt.Errorf("读取备份数据库版本: %w", err)
	}
	if err := db.CheckSchemaCompatibility(version); err != nil {
		return 0, err
	}
	if expectedVersion != nil && version != *expectedVersion {
		return 0, fmt.Errorf("备份数据库的结构版本为 %d，预期为 %d", version, *expectedVersion)
	}
	if version == 0 && expectedVersion == nil {
		return 0, errors.New("备份缺少 LectureLens 数据库的结构版本")
	}
	input, err := openSnapshot(filename)
	if err != nil {
		return 0, err
	}
	defer input.Close()
	var check string
	if err := input.QueryRowContext(ctx, `PRAGMA quick_check(1)`).Scan(&check); err != nil {
		return 0, fmt.Errorf("备份数据库校验失败: %w", err)
	}
	if check != "ok" {
		return 0, errors.New("备份数据库未能通过完整性校验")
	}
	return version, nil
}

// inspectDatabase counts pre-existing missing files. Restore also rewrites every
// managed file reference to the destination, keeping pending file deletions portable.
func inspectDatabase(ctx context.Context, filename, originalRoot, targetRoot, filesRoot string, restore bool, expectedVersion *int) (int, int, error) {
	version, err := verifyDatabase(ctx, filename, expectedVersion)
	if err != nil {
		return 0, 0, err
	}
	var conn *sql.DB
	if restore {
		store, err := db.Open(filename)
		if err != nil {
			return 0, 0, err
		}
		defer store.Close()
		conn = store.DB()
	} else {
		input, err := openSnapshot(filename)
		if err != nil {
			return 0, 0, err
		}
		defer input.Close()
		conn = input
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	missing := make(map[string]struct{})
	for _, column := range storedFileColumns {
		count, err := haveTable(ctx, tx, column.table)
		if err != nil {
			return 0, 0, err
		}
		if count == 0 && (column.table == "media_imports" && version < 27 || column.optional || version == 0 && !restore) {
			continue
		}
		if err := inspectPaths(ctx, tx, column, originalRoot, targetRoot, filesRoot, restore, missing); err != nil {
			return 0, 0, err
		}
	}
	return version, len(missing), tx.Commit()
}

func haveTable(ctx context.Context, tx *sql.Tx, name string) (int, error) {
	var count int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE type='table' AND name=?`, name).Scan(&count)
	return count, err
}

func inspectPaths(ctx context.Context, tx *sql.Tx, column fileColumn, originalRoot, targetRoot, filesRoot string, restore bool, missing map[string]struct{}) error {
	rows, err := tx.QueryContext(ctx, fmt.Sprintf(`SELECT %s, %s FROM %s`, column.key, column.column, column.table))
	if err != nil {
		return err
	}
	type pathUpdate struct{ key, value string }
	var updates []pathUpdate
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			_ = rows.Close()
			return err
		}
		if value == "" || column.table == "documents" && isRemoteDocument(value) {
			continue
		}
		rel := managedRelativePath(originalRoot, value, column.root)
		if rel == "" {
			rel = relocatedLegacyPath(filesRoot, value, column.root)
		}
		var target string
		if rel != "" {
			staged := filepath.Join(filesRoot, filepath.FromSlash(rel))
			if info, err := os.Lstat(staged); (err != nil || !info.Mode().IsRegular()) && !column.optional {
				missing[value] = struct{}{}
			}
			target = filepath.Join(targetRoot, filepath.FromSlash(rel))
		} else if !column.optional {
			missing[value] = struct{}{}
		}
		if restore && value != target {
			updates = append(updates, pathUpdate{key: key, value: target})
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, item := range updates {
		if column.optional {
			if item.value != "" {
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO pending_file_deletions (file_path, scope_kind, scope_id)
					SELECT ?, scope_kind, scope_id FROM pending_file_deletions WHERE file_path = ?`, item.value, item.key); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM pending_file_deletions WHERE file_path = ?`, item.key); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET %s = ? WHERE %s = ?`, column.table, column.column, column.key), item.value, item.key); err != nil {
			return err
		}
	}
	return nil
}

func isRemoteDocument(value string) bool {
	return strings.HasPrefix(value, "canvas://") || strings.HasPrefix(value, "https://") || strings.HasPrefix(value, "http://")
}

func portableAbsolute(value string) bool {
	value = strings.ReplaceAll(value, `\`, "/")
	return strings.HasPrefix(value, "/") || len(value) > 2 && value[1:3] == ":/"
}

func managedRelativePath(root, value, expectedRoot string) string {
	root = path.Clean(strings.ReplaceAll(root, `\`, "/"))
	value = path.Clean(strings.ReplaceAll(value, `\`, "/"))
	prefix := strings.TrimRight(root, "/") + "/"
	if !strings.HasPrefix(value, prefix) {
		windowsPath := len(root) > 2 && root[1:3] == ":/"
		if !windowsPath || len(value) < len(prefix) || !strings.EqualFold(value[:len(prefix)], prefix) {
			return ""
		}
	}
	rel := value[len(prefix):]
	if !validManagedFile(rel, expectedRoot) {
		return ""
	}
	return rel
}

// Older CLI profiles could persist relative paths. A manually moved profile can
// also retain its old absolute prefix. Only recognize an owned file that exists
// within the copied media tree, without ever opening the original path.
func relocatedLegacyPath(filesRoot, value, expectedRoot string) string {
	parts := strings.Split(path.Clean(strings.ReplaceAll(value, `\`, "/")), "/")
	if len(parts) < 3 {
		return ""
	}
	rel := strings.Join(parts[len(parts)-3:], "/")
	if !validManagedFile(rel, expectedRoot) {
		return ""
	}
	info, err := os.Lstat(filepath.Join(filesRoot, filepath.FromSlash(rel)))
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return rel
}

func validManagedFile(rel, expectedRoot string) bool {
	top, _, _ := strings.Cut(rel, "/")
	if !allowedEntry(rel) || expectedRoot != "" && top != expectedRoot {
		return false
	}
	// Pending deletions can only target original media, never the database or metadata.
	return top == "docs" || top == "media" || top == "snapshots"
}
