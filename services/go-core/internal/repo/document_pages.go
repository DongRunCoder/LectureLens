package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Use the page ledger, never a high-water mark. A legacy checkpoint may
// have advanced past holes or a page may complete after another one.
func (r *Repository) ClaimOCRPage(ctx context.Context, job Job, ttl time.Duration) (DocumentPage, bool, error) {
	var p DocumentPage
	if ttl <= 0 {
		return p, false, ErrInvalidInput
	}
	err := r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		if err := requireDocumentJob(ctx, tx, job); err != nil {
			return err
		}
		var keywords string
		now := time.Now()
		err := tx.QueryRowContext(ctx, `SELECT p.id,p.document_id,p.page_no,p.keywords_json,t.revision,t.generation
 FROM document_page_tasks t JOIN documents d ON d.id=t.document_id AND d.revision=t.revision
 JOIN document_pages p ON p.document_id=d.id AND p.page_no=t.page_no
 WHERE d.id=? AND (t.state='queued' OR t.state='running' AND t.lease_until_ms<=?) AND t.retry_at_ms<=?
 AND (t.generation>0 OR (p.needs_vision=1 AND trim(p.enhanced_markdown)=''))
 ORDER BY t.generation DESC,t.page_no LIMIT 1`, job.TargetID, now.UnixMilli(), now.UnixMilli()).Scan(&p.ID, &p.DocumentID, &p.PageNo, &keywords, &p.Revision, &p.Generation)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		_ = json.Unmarshal([]byte(keywords), &p.Keywords)
		p.NeedsVision = true
		p.LeaseToken, err = newUUID()
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE document_page_tasks SET state='running',lease_token=?,lease_until_ms=?,attempts=attempts+1
 WHERE document_id=? AND revision=? AND page_no=? AND generation=?`, p.LeaseToken, now.Add(ttl).UnixMilli(), p.DocumentID, p.Revision, p.PageNo, p.Generation)
		return err
	})
	return p, err == nil && p.LeaseToken != "", err
}

func (r *Repository) ReleaseOCRPage(ctx context.Context, p DocumentPage) error {
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE document_page_tasks SET state='queued',lease_until_ms=0,lease_token='' WHERE document_id=? AND revision=? AND page_no=? AND generation=? AND state='running' AND lease_token=?`, p.DocumentID, p.Revision, p.PageNo, p.Generation, p.LeaseToken)
		return err
	})
}

func completeOCRPage(ctx context.Context, tx *sql.Tx, p DocumentPage) error {
	res, err := tx.ExecContext(ctx, `UPDATE document_page_tasks SET state='done',lease_until_ms=0,lease_token='',error_code='',result_revision=result_revision+1 WHERE document_id=? AND revision=? AND page_no=? AND generation=? AND state='running' AND lease_token=? AND lease_until_ms>?`, p.DocumentID, p.Revision, p.PageNo, p.Generation, p.LeaseToken, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return ErrResultInputsChanged
	}
	return nil
}

func (r *Repository) RetryDocument(ctx context.Context, job Job, code string) error {
	return r.store.WriteTx(ctx, func(tx *sql.Tx) error {
		if err := requireDocumentJob(ctx, tx, job); err != nil {
			return err
		}
		state := "queued"
		due := time.Now().Add(time.Second << min(5, job.Attempts)).UnixMilli()
		if job.Attempts >= 2 {
			state = "paused"
			due = 0
		}
		_, err := tx.ExecContext(ctx, `UPDATE jobs SET attempts=attempts+1,retry_at_ms=?,state=?,error_code=?,updated_at=? WHERE id=?`, due, state, code, nowRFC3339(), job.ID)
		return err
	})
}
