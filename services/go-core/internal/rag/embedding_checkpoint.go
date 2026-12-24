package rag

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

var errEmbeddingRunSuperseded = errors.New("索引任务已被新的重建请求替代。")

type embeddingGuard func(func() error) error

func (guard embeddingGuard) check() error {
	if guard == nil {
		return nil
	}
	return guard(func() error { return nil })
}

type embeddingRun struct {
	courseID   string
	generation string
	attempt    string
}

func sourceSnapshot(candidates []indexCandidate) string {
	hash := sha256.New()
	encoder := json.NewEncoder(hash)
	for _, candidate := range candidates {
		// candidate.Hash already covers the full normalized source body.
		candidate.Text = ""
		_ = encoder.Encode(candidate)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// A salted fingerprint binds resumption to the same provider chain without
// persisting credentials. Reordering endpoints or changing a key starts fresh.
func embeddingCredentialStamp(generation string, targets []EmbeddingRouteTarget) string {
	hash := sha256.New()
	encoder := json.NewEncoder(hash)
	_ = encoder.Encode(generation)
	for _, target := range targets {
		_ = encoder.Encode([2]string{target.spaceKey(), target.APIKey})
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func (e *Engine) beginEmbeddingRun(ctx context.Context, courseID string, candidates []indexCandidate, targets []EmbeddingRouteTarget, refresh bool, guard embeddingGuard) (embeddingRun, error) {
	run := embeddingRun{courseID: courseID, generation: rand.Text(), attempt: rand.Text()}
	snapshot := sourceSnapshot(candidates)
	err := e.store.WriteTxGuarded(ctx, func(tx *sql.Tx) error {
		if err := repo.CheckBatch(ctx, tx); err != nil {
			return err
		}
		current, err := collectCourseCandidates(ctx, tx, courseID)
		if err != nil {
			return err
		}
		if !slices.Equal(candidates, current) {
			return errEmbeddingSourcesChanged
		}
		var existing, previousSnapshot, credential string
		var previousRefresh bool
		err = tx.QueryRowContext(ctx, `
			SELECT generation_id, source_snapshot, credential_stamp, refresh
			FROM course_embedding_runs WHERE course_id = ?`, courseID).
			Scan(&existing, &previousSnapshot, &credential, &previousRefresh)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && previousSnapshot == snapshot && credential == embeddingCredentialStamp(existing, targets) {
			if previousRefresh && !refresh {
				return errEmbeddingRunSuperseded
			}
			if refresh == previousRefresh {
				run.generation = existing
				_, err := tx.ExecContext(ctx, `UPDATE course_embedding_runs SET attempt_id = ? WHERE course_id = ?`, run.attempt, courseID)
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM course_embedding_runs WHERE course_id = ?`, courseID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO course_embedding_runs (course_id, generation_id, attempt_id, source_snapshot, credential_stamp, refresh)
			VALUES (?, ?, ?, ?, ?, ?)`, courseID, run.generation, run.attempt, snapshot, embeddingCredentialStamp(run.generation, targets), refresh)
		return err
	}, guard)
	return run, err
}

type embeddingRowQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (run embeddingRun) check(ctx context.Context, db embeddingRowQueryer) error {
	if err := repo.CheckBatch(ctx, db); err != nil {
		return err
	}
	var attempt string
	err := db.QueryRowContext(ctx, `SELECT attempt_id FROM course_embedding_runs WHERE course_id = ?`, run.courseID).Scan(&attempt)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return errEmbeddingSourcesChanged
	case err != nil:
		return err
	case attempt != run.attempt:
		return errEmbeddingRunSuperseded
	}
	return nil
}

type embeddingPublication struct {
	space      string
	generation string
}

func readEmbeddingPublication(ctx context.Context, db embeddingRowQueryer, courseID string) (embeddingPublication, error) {
	var p embeddingPublication
	err := db.QueryRowContext(ctx, `SELECT embedding_space, generation_id FROM course_embedding_publications WHERE course_id = ?`, courseID).
		Scan(&p.space, &p.generation)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return p, err
}

func embeddingInputsStamp(inputs []string) string {
	blob, _ := json.Marshal(inputs)
	return contentHash("passage-layout-2\x00" + string(blob))
}

func (e *Engine) loadEmbeddingBatch(ctx context.Context, run embeddingRun, space string, batch int, inputs []string) ([][]float32, error) {
	var stamp string
	var count, dimensions int
	var blob []byte
	err := e.store.DB().QueryRowContext(ctx, `
		SELECT b.input_stamp, b.item_count, b.dimensions, b.vectors
		FROM course_embedding_batches b JOIN course_embedding_runs r ON r.course_id = b.course_id
		WHERE b.course_id = ? AND b.embedding_space = ? AND b.batch_index = ? AND r.attempt_id = ?`,
		run.courseID, space, batch, run.attempt).Scan(&stamp, &count, &dimensions, &blob)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if stamp != embeddingInputsStamp(inputs) || count != len(inputs) || dimensions <= 0 || len(blob) != dimensions*count*4 {
		return nil, nil
	}
	vectors := make([][]float32, count)
	for i := range vectors {
		vectors[i] = DecodeVector(blob[i*dimensions*4 : (i+1)*dimensions*4])
		if !(CosineSimilarity(vectors[i], vectors[i]) > 0) {
			return nil, nil
		}
	}
	return vectors, nil
}

func (e *Engine) saveEmbeddingBatch(ctx context.Context, run embeddingRun, space string, batch int, inputs []string, vectors [][]float32, guard embeddingGuard) error {
	blob := make([]byte, 0, len(vectors)*len(vectors[0])*4)
	for _, vector := range vectors {
		blob = append(blob, EncodeVector(vector)...)
	}
	return e.store.WriteDurableTxGuarded(ctx, func(tx *sql.Tx) error {
		if err := run.check(ctx, tx); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO course_embedding_batches (course_id, embedding_space, batch_index, input_stamp, item_count, dimensions, vectors)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(course_id, embedding_space, batch_index) DO UPDATE SET
			    input_stamp = excluded.input_stamp, item_count = excluded.item_count, dimensions = excluded.dimensions, vectors = excluded.vectors`,
			run.courseID, space, batch, embeddingInputsStamp(inputs), len(vectors), len(vectors[0]), blob)
		return err
	}, guard)
}

func (e *Engine) discardEmbeddingBatches(ctx context.Context, run embeddingRun, space string, guard embeddingGuard) error {
	return e.store.WriteTxGuarded(ctx, func(tx *sql.Tx) error {
		if err := run.check(ctx, tx); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM course_embedding_batches WHERE course_id = ? AND embedding_space = ?`, run.courseID, space)
		return err
	}, guard)
}

func (e *Engine) requestEmbeddingBatch(ctx context.Context, run embeddingRun, target EmbeddingRouteTarget, input []string, guard embeddingGuard) (EmbedResult, error) {
	if err := guard.check(); err != nil {
		return EmbedResult{}, err
	}
	if err := run.check(ctx, e.store.DB()); err != nil {
		return EmbedResult{}, err
	}
	if ctx.Value(backgroundIndex{}) != nil {
		select {
		case <-ctx.Done():
			return EmbedResult{}, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
		var idle bool
		if err := e.store.DB().QueryRowContext(ctx, "SELECT "+idleCourse+" FROM courses c WHERE id=?", run.courseID).Scan(&idle); err != nil || !idle {
			return EmbedResult{}, errEmbeddingSourcesChanged
		}
		if err := guard.check(); err != nil {
			return EmbedResult{}, err
		}
	}
	result, err := e.embedder.EmbedTexts(ctx, target.APIKey, target.BaseURL, target.Model, run.courseID, input)
	if err == nil && len(result.Vectors) != len(input) {
		return result, fmt.Errorf("编码服务未返回完整的向量批次")
	}
	return result, err
}
