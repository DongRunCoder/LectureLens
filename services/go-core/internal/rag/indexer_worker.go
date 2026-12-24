package rag

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

// A source's revision is its persistent queue ticket. Only a successful
// publication of this exact snapshot can advance its watermark.
type backgroundIndex struct{}

const idleCourse = `NOT EXISTS (SELECT 1 FROM lectures WHERE course_id=c.id AND status='recording')
 AND NOT EXISTS (SELECT 1 FROM jobs j JOIN lectures l ON l.id=substr(j.target_id,1,instr(j.target_id,':')-1)
 WHERE l.course_id=c.id AND j.job_type='ppt_repair' AND j.state IN ('queued','running'))
 AND NOT EXISTS (SELECT 1 FROM audio_chunks a JOIN lectures l ON l.id=a.lecture_id WHERE l.course_id=c.id AND a.asr_status='saved')`

type scheduleIndex func(context.Context, string, string) error

func (e *Engine) RunIndexer(ctx context.Context, v *secrets.Vault, schedule scheduleIndex) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, guard := v.CaptureEmbeddingCredentials()
			_ = e.scanPending(ctx, guard, schedule)
		}
	}
}

func (e *Engine) IndexScheduled(ctx context.Context, id, chain string, guard func(func() error) error) (IndexReport, error) {
	spaces := []string{}
	for _, target := range e.buildEmbeddingTargets("", "", "") {
		spaces = append(spaces, target.spaceKey())
	}
	if contentHash(strings.Join(spaces, "/")) != chain {
		return IndexReport{}, errEmbeddingSourcesChanged
	}
	return e.indexCourse(context.WithValue(ctx, backgroundIndex{}, chain), id, "", "", "", false, guard)
}

func (e *Engine) scanPending(ctx context.Context, guard embeddingGuard, schedule scheduleIndex) error {
	targets := e.buildEmbeddingTargets("", "", "")
	if len(targets) == 0 {
		return nil
	}
	spaces := []string{}
	available := false
	for _, t := range targets {
		spaces = append(spaces, t.spaceKey())
		if !e.embedder.breaker.CoolingDown(embeddingRoute(t.BaseURL, t.Model), t.APIKey) {
			available = true
		}
	}
	// Leave the source revision queued, without opening a new run every tick.
	if !available {
		return nil
	}
	chain := contentHash(strings.Join(spaces, "/"))
	rows, err := e.store.DB().QueryContext(ctx, `SELECT c.id FROM courses c WHERE `+idleCourse+`
 AND NOT EXISTS (SELECT 1 FROM course_embedding_runs r WHERE r.course_id=c.id AND refresh=1)
 AND (EXISTS(SELECT 1 FROM documents WHERE is_active=1 AND course_id=c.id AND parse_status IN ('ready','partial')
 AND index_revision>0 AND (indexed_revision!=index_revision OR indexed_space!=?))
 OR EXISTS(SELECT 1 FROM lectures WHERE course_id=c.id AND status IN ('recorded','repaired','recovered','imported')
 AND index_revision>0 AND (indexed_revision!=index_revision OR indexed_space!=?))) ORDER BY c.id`, chain, chain)
	if err != nil {
		return err
	}
	defer rows.Close()
	var courses []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		courses = append(courses, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range courses {
		if err := guard.check(); err != nil {
			return err
		}
		if err := schedule(ctx, id, chain); err != nil {
			return err
		}
	}
	return nil
}

func advanceWatermarks(ctx context.Context, tx *sql.Tx, id, chain string) error {
	if _, err := tx.ExecContext(ctx, "UPDATE documents SET indexed_revision=index_revision,indexed_space=? WHERE is_active=1 AND course_id=? AND parse_status IN ('ready','partial')", chain, id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE lectures SET indexed_revision=index_revision,indexed_space=? WHERE course_id=? AND status IN ('recorded','repaired','recovered','imported')", chain, id)
	return err
}
