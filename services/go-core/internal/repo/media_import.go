package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

const MediaJob = "media_split"

type MediaOptions struct {
	Translate bool `json:"translate"`
	Local     bool `json:"audio_local_only"`
}

type MediaSlice struct {
	Start int64  `json:"start_sample"`
	End   int64  `json:"end_sample"`
	Path  string `json:"-"`
	Hash  string `json:"-"`
}
type MediaManifest struct {
	Rate   int64        `json:"sample_rate"`
	Count  int64        `json:"sample_count"`
	Slices []MediaSlice `json:"slices"`
}

func (r *Repository) ScheduleMedia(ctx context.Context, id, lecture, request, path, hash string, options MediaOptions) (j Job, err error) {
	if len(request) > 128 || request == "" {
		return j, ErrInvalidInput
	}
	data, _ := json.Marshal(options)
	err = r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		var status string
		if e := tx.QueryRowContext(ctx, "SELECT status FROM lectures WHERE id=?", lecture).Scan(&status); e != nil {
			return e
		}
		if status == "recording" {
			return ErrRecordingActive
		}
		var previous, digest string
		e := tx.QueryRowContext(ctx, "SELECT job_id,sha256 FROM media_imports WHERE lecture_id=? AND request_id=?", lecture, request).Scan(&previous, &digest)
		if e == nil {
			if digest != hash {
				return ErrJobConflict
			}
			j, e = scanJob(tx.QueryRowContext(ctx, "SELECT "+jobFields+" FROM jobs WHERE id=?", previous))
			if e == nil && string(data) != j.Parameters {
				return ErrJobConflict
			}
			return e
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		j, e = enqueueJob(ctx, tx, JobSpec{Type: MediaJob, Target: lecture, Revision: id, Parameters: string(data), Total: 1})
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, `INSERT INTO media_imports(id,lecture_id,request_id,original_path,sha256,job_id,created_at) VALUES(?,?,?,?,?,?,?)`, id, lecture, request, path, hash, j.ID, nowRFC3339())
		return e
	})
	return
}
func (r *Repository) MediaOriginal(ctx context.Context, lecture, id string) (c AudioChunk, err error) {
	err = r.store.DB().QueryRowContext(ctx, `SELECT id,lecture_id,original_path,sha256,start_ms,start_ms+coalesce((sample_count+8)/16,0),created_at FROM media_imports WHERE lecture_id=? AND id=?`, lecture, id).Scan(&c.ID, &c.LectureID, &c.FilePath, &c.SHA256, &c.StartMS, &c.EndMS, &c.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	c.ASRStatus = "split"
	c.SeqIndex = -1
	return
}
func (r *Repository) CommitMedia(ctx context.Context, j Job, m MediaManifest) (Job, error) {
	var opts MediaOptions
	if json.Unmarshal([]byte(j.Parameters), &opts) != nil || m.Rate != 16000 || m.Count < 16 || m.Count > 6*3600*m.Rate || len(m.Slices) == 0 {
		return Job{}, ErrInvalidInput
	}
	return r.CommitJobStep(ctx, j, JobStep{State: "done", Progress: 1, ResultRef: j.InputRevision}, func(tx *sql.Tx) error {
		var status string
		var start int64
		var seq int
		if err := tx.QueryRowContext(ctx, `SELECT status,duration_ms,coalesce((SELECT max(seq_index)+1 FROM audio_chunks WHERE lecture_id=?),0) FROM lectures WHERE id=?`, j.TargetID, j.TargetID).Scan(&status, &start, &seq); err != nil {
			return err
		}
		if status == "recording" {
			return ErrRecordingActive
		}
		now := nowRFC3339()
		var cursor int64
		for i, part := range m.Slices {
			if part.Start != cursor || part.End <= cursor || part.End-cursor > 30*m.Rate || part.Path == "" || len(part.Hash) != 64 {
				return ErrInvalidInput
			}
			id, err := newUUID()
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO audio_chunks(id,lecture_id,seq_index,start_ms,end_ms,file_path,asr_status,sha256,created_at,translation_pending,audio_local_only)
                    VALUES(?,?,?,?,?,?,'saved',?,?,?,?)`, id, j.TargetID, seq+i, start+(part.Start+8)/16, start+(part.End+8)/16, part.Path, part.Hash, now, opts.Translate, opts.Local)
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO media_slices(import_id,seq_index,start_sample,end_sample,chunk_id) VALUES(?,?,?,?,?)`, j.InputRevision, i, part.Start, part.End, id); err != nil {
				return err
			}
			cursor = part.End
		}
		if cursor != m.Count {
			return ErrInvalidInput
		}
		res, err := tx.ExecContext(ctx, `UPDATE media_imports SET start_ms=?,sample_rate=?,sample_count=? WHERE id=? AND job_id=? AND sample_count IS NULL`, start, m.Rate, m.Count, j.InputRevision, j.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrJobConflict
		}
		_, err = tx.ExecContext(ctx, `UPDATE lectures SET status='recorded',duration_ms=?,updated_at=? WHERE id=?`, start+(cursor+8)/16, now, j.TargetID)
		return err
	})
}
