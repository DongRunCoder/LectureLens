package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

const SummaryJob = "lecture_summary"

type SummaryInput struct {
	Lecture        string `json:"lecture_id"`
	Document       string `json:"document_id"`
	Repair         string `json:"repair_id"`
	SummaryVersion int64  `json:"summary_revision"`
	LectureVersion int64  `json:"lecture_version"`
	DocVersion     int64  `json:"doc_version"`
}

func (r *Repository) SummaryData(ctx context.Context, lecture string) (structured json.RawMessage, repair string, err error) {
	var raw string
	err = r.store.DB().QueryRowContext(ctx, "SELECT summary_structured,summary_job_id FROM lectures WHERE id=?", lecture).Scan(&raw, &repair)
	if !json.Valid([]byte(raw)) {
		raw = "{}"
	}
	return json.RawMessage(raw), repair, err
}
func (r *Repository) QueueSummary(ctx context.Context, lecture, repair string) (out Job, err error) {
	err = r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		in := SummaryInput{Lecture: lecture}
		err := tx.QueryRowContext(ctx, `SELECT d.id,j.id,l.summary_revision,l.index_revision,d.index_revision FROM lectures l
            JOIN jobs j ON l.summary_job_id=j.id AND j.state='done'
            JOIN documents d ON j.target_id=l.id||':'||d.id AND d.course_id=l.course_id
            WHERE l.id=? AND l.status!='recording' AND (?='' OR j.id=?)`, lecture, repair, repair).Scan(&in.Document, &in.Repair, &in.SummaryVersion, &in.LectureVersion, &in.DocVersion)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrJobConflict
		}
		if err != nil {
			return err
		}
		data, _ := json.Marshal(in)
		out, err = enqueueJob(ctx, tx, JobSpec{Type: SummaryJob, Target: lecture, Revision: fmt.Sprint(in.SummaryVersion), Parameters: string(data), Total: 1})
		return err
	})
	return
}
func (r *Repository) StoreSummary(ctx context.Context, j Job, in SummaryInput, summary, structured string, guard func(func() error) error) (Job, error) {
	if !json.Valid([]byte(structured)) {
		return Job{}, ErrInvalidInput
	}
	return r.CommitJobStep(ctx, j, JobStep{State: "done", Progress: 1, ResultRef: in.Lecture}, func(tx *sql.Tx) error {
		return guard(func() error {
			res, err := tx.ExecContext(ctx, `UPDATE lectures SET summary_structured=?,summary_markdown=?,summary_revision=summary_revision+1,updated_at=?
            WHERE id=? AND status!='recording' AND summary_job_id=? AND summary_revision=? AND index_revision=?
            AND EXISTS(SELECT 1 FROM documents WHERE id=? AND index_revision=?)`, structured, summary, nowRFC3339(), in.Lecture, in.Repair, in.SummaryVersion, in.LectureVersion, in.Document, in.DocVersion)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return ErrJobConflict
			}
			return nil
		})
	})
}
