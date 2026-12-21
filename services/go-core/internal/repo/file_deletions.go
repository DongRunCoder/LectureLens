package repo

import (
	"context"
	"database/sql"
)

func (r *Repository) ListPendingFileDeletions(ctx context.Context) ([]string, error) {
	rows, err := r.store.DB().QueryContext(ctx, `SELECT file_path FROM pending_file_deletions ORDER BY file_path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, rows.Err()
}

func (r *Repository) MediaFileReferenced(ctx context.Context, original, absolute string) (bool, error) {
	var referenced bool
	err := r.store.DB().QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM documents WHERE file_path IN (?, ?)
		UNION ALL SELECT 1 FROM audio_chunks WHERE file_path IN (?, ?)
		UNION ALL SELECT 1 FROM snapshots WHERE image_path IN (?, ?)
	)`, original, absolute, original, absolute, original, absolute).Scan(&referenced)
	return referenced, err
}

func (r *Repository) CompleteFileDeletion(ctx context.Context, filePath string) error {
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM pending_file_deletions WHERE file_path = ?`, filePath)
		return err
	})
}
