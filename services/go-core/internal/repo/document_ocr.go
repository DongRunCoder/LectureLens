package repo

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"time"
)

type OCRPrice struct {
	Profile        string
	Micros         int64
	Cloud, Unknown bool
}
type OCRConfirmation struct {
	QuoteID string `json:"quote_id"`
	Mode    string `json:"mode"`
	Pages   []int  `json:"page_numbers"`
}
type OCRDecision struct {
	QuoteID                 string
	Numbers                 []int
	Cost                    float64
	Unknown, Local, Waiting bool
}

// Bind approval to the current document, routes, unit rates and pending set.
// Subsequent completions shrink that set without prompting again.
func (r *Repository) DecideOCR(ctx context.Context, j Job, price OCRPrice, c *OCRConfirmation) (q OCRDecision, err error) {
	err = r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		var state, mode, approval, prior string
		var revision int
		if err := tx.QueryRowContext(ctx, `SELECT j.state,d.revision,d.ocr_selection,d.ocr_approval,d.quote_id FROM jobs j JOIN documents d ON d.id=j.target_id WHERE j.id=? AND j.target_id=? AND j.generation=? AND d.parse_status='partial'`, j.ID, j.TargetID, j.Generation).Scan(&state, &revision, &mode, &approval, &prior); err != nil {
			return ErrJobConflict
		}
		rows, e := tx.QueryContext(ctx, `SELECT DISTINCT page_no FROM document_page_tasks WHERE document_id=? AND revision=? AND state IN ('queued','running') ORDER BY page_no`, j.TargetID, revision)
		if e != nil {
			return e
		}
		defer rows.Close()
		pending := map[int]bool{}
		for rows.Next() {
			var n int
			if err := rows.Scan(&n); err != nil {
				return err
			}
			q.Numbers = append(q.Numbers, n)
			pending[n] = true
		}
		if err := rows.Err(); err != nil {
			return err
		}
		q.Local = mode == "local"
		micros := price.Micros * int64(len(pending))
		q.Cost = float64(micros) / 1e6
		q.Unknown = price.Unknown
		if q.Local || !price.Cloud {
			q.Cost = 0
			q.Unknown = false
		}
		runnable := state == "queued" || state == "running"
		q.Waiting = state == "awaiting_confirmation" || runnable && !q.Local && price.Cloud && approval != price.Profile && (len(pending) > 25 || approval != "")
		if !q.Waiting {
			if c != nil {
				return ErrJobConflict
			}
			return nil
		}
		q.QuoteID = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprint(j.ID, "/", j.Generation, "/", revision, "/", price.Profile, "/", micros, "/", q.Numbers))))
		if c == nil {
			if state == "awaiting_confirmation" && prior == q.QuoteID {
				return nil
			}
			if _, err := tx.ExecContext(ctx, `UPDATE documents SET quote_id=?,quoted_micros=? WHERE id=?`, q.QuoteID, micros, j.TargetID); err != nil {
				return err
			}
			_, e = tx.ExecContext(ctx, `UPDATE jobs SET state='awaiting_confirmation',updated_at=? WHERE id=?`, nowRFC3339(), j.ID)
			return e
		}
		if state != "awaiting_confirmation" || prior != q.QuoteID || c.QuoteID != q.QuoteID {
			return ErrJobConflict
		}
		if c.Mode != "local" && !price.Cloud {
			return ErrJobConflict
		}
		switch c.Mode {
		case "all", "local":
			if len(c.Pages) != 0 {
				return ErrInvalidInput
			}
		case "selected":
			if len(c.Pages) == 0 {
				return ErrInvalidInput
			}
			for _, n := range c.Pages {
				if !pending[n] {
					return ErrInvalidInput
				}
				delete(pending, n)
			}
			for n := range pending {
				if _, err := tx.ExecContext(ctx, `UPDATE document_page_tasks SET state='skipped',lease_token='',lease_until_ms=0 WHERE document_id=? AND revision=? AND page_no=? AND state IN ('queued','running')`, j.TargetID, revision, n); err != nil {
					return err
				}
			}
		default:
			return ErrInvalidInput
		}
		if _, err := tx.ExecContext(ctx, `UPDATE documents SET quote_id='',ocr_approval=?,ocr_selection=? WHERE id=?`, price.Profile, c.Mode, j.TargetID); err != nil {
			return err
		}
		q.Waiting = false
		return persistDocumentJobProgress(ctx, tx, j, "queued", "", "{}")
	})
	return
}

func (r *Repository) RescanPage(ctx context.Context, id string, n int) error {
	return r.store.WriteDurableTx(ctx, func(tx *sql.Tx) error {
		var rev, gen int
		if err := tx.QueryRowContext(ctx, `SELECT d.revision,coalesce((SELECT max(generation) FROM document_page_tasks WHERE document_id=d.id AND page_no=?1),0)+1 FROM documents d JOIN document_pages p ON p.document_id=d.id WHERE d.id=?2 AND p.page_no=?1 AND d.is_active=1 AND d.parse_status='ready'`, n, id).Scan(&rev, &gen); err != nil {
			return ErrJobConflict
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO document_page_tasks(document_id,revision,page_no,generation) VALUES(?,?,?,?)`, id, rev, n, gen); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE documents SET ocr_approval='',quote_id='' WHERE id=?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE jobs SET state='failed', pause_reason='' WHERE target_id=? AND job_type='document_ocr' AND state='cancelled'`, id); err != nil {
			return err
		}
		return queueDocumentProcessing(ctx, tx, Document{ID: id, ParseStatus: "ready"})
	})
}

func (r *Repository) ReturnOCRPage(ctx context.Context, p DocumentPage, failed bool) error {
	due := int64(0)
	if failed {
		due = time.Now().Add(time.Second).UnixMilli()
	}
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE document_page_tasks SET state='queued',lease_until_ms=0,lease_token='',retry_at_ms=? WHERE document_id=? AND revision=? AND page_no=? AND generation=? AND state='running' AND lease_token=?`, due, p.DocumentID, p.Revision, p.PageNo, p.Generation, p.LeaseToken)
		return err
	})
}
