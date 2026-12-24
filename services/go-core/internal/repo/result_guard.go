package repo

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
)

var ErrResultInputsChanged = errors.New("inputs changed while preparing result")

// ResultGuard is local to one operation. It checks the dependencies actually
// used by that operation, without retaining a database transaction during I/O.
type ResultGuard struct {
	store       *db.Store
	credentials func(func() error) error
	checks      []func(context.Context, *sql.Tx) error
}

func (r *Repository) NewResultGuard(credentials func(func() error) error) *ResultGuard {
	return &ResultGuard{store: r.store, credentials: credentials}
}

func (g *ResultGuard) Require(check func(context.Context, *sql.Tx) error) {
	g.checks = append(g.checks, check)
}

func (g *ResultGuard) RequireCourse(courseID string) {
	g.Require(func(ctx context.Context, tx *sql.Tx) error {
		var found bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM courses WHERE id = ?)`, courseID).Scan(&found)
		if err == nil && !found {
			return ErrResultInputsChanged
		}
		return err
	})
}

func (g *ResultGuard) RequireEvidence(courseID string, hits []KnowledgeHit) {
	if len(hits) == 0 {
		return
	}
	hits = slices.Clone(hits)
	g.Require(func(ctx context.Context, tx *sql.Tx) error {
		for _, hit := range hits {
			if err := checkKnowledgeEvidence(ctx, tx, courseID, hit); err != nil {
				return err
			}
		}
		return nil
	})
}

func (g *ResultGuard) CheckCredential(ctx context.Context) error {
	if g.credentials != nil {
		return g.credentials(ctx.Err)
	}
	return ctx.Err()
}

// Check validates sources against one read snapshot. Call before dispatching
// a draft to a model and again immediately before delivering a read-only result.
func (g *ResultGuard) Check(ctx context.Context) error {
	if err := g.CheckCredential(ctx); err != nil || len(g.checks) == 0 {
		return err
	}
	tx, err := g.store.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := g.checkInputs(ctx, tx); err != nil {
		return err
	}
	return g.CheckCredential(ctx)
}

// Write rechecks sources in the same transaction as the result and serializes
// its commit with changes to the credential configuration.
func (g *ResultGuard) Write(ctx context.Context, write func(*sql.Tx) error) error {
	if err := g.CheckCredential(ctx); err != nil {
		return err
	}
	return g.store.WriteTxGuarded(ctx, func(tx *sql.Tx) error {
		if err := g.checkInputs(ctx, tx); err != nil {
			return err
		}
		return write(tx)
	}, g.credentials)
}

func (g *ResultGuard) checkInputs(ctx context.Context, tx *sql.Tx) error {
	for _, check := range g.checks {
		if err := check(ctx, tx); err != nil {
			return err
		}
	}
	return nil
}

// BindSourceText records which version of an excerpt's source was read, before
// trimming the excerpt for presentation. The revision is internal to Go Core.
func (hit *KnowledgeHit) BindSourceText(raw, alternate, translation string) {
	body := raw + "\n" + alternate
	if hit.Kind == "transcript" {
		body = raw
		if alternate != "" {
			body = alternate
		}
		if translation != "" {
			body += "\n" + translation
		}
	}
	hit.sourceRevision = knowledgeRevision(body)
}

func knowledgeRevision(body string) [sha256.Size]byte {
	return sha256.Sum256([]byte(strings.TrimSpace(body)))
}

func checkKnowledgeEvidence(ctx context.Context, tx *sql.Tx, courseID string, hit KnowledgeHit) error {
	var source knowledgeSource
	var idColumn string
	switch hit.Kind {
	case "slide":
		source, idColumn = knowledgeSources[0], "p.id"
	case "transcript":
		source, idColumn = knowledgeSources[1], "s.id"
	case "snapshot":
		source, idColumn = knowledgeSources[2], "b.id"
	default:
		return ErrResultInputsChanged
	}
	var current KnowledgeHit
	err := tx.QueryRowContext(ctx, source.statement+" WHERE "+source.scope+" = ? AND "+idColumn+" = ?", courseID, hit.SourceID).Scan(
		&current.Kind, &current.SourceID, &current.DocumentID, &current.LectureID, &current.Title,
		&current.PageNo, &current.TimestampMS, &current.Snippet, &current.DocType,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrResultInputsChanged
	}
	if err != nil {
		return err
	}
	if hit.DocumentID != current.DocumentID || hit.LectureID != current.LectureID || hit.Title != current.Title ||
		hit.PageNo != current.PageNo || hit.TimestampMS != current.TimestampMS || hit.DocType != current.DocType {
		return ErrResultInputsChanged
	}
	if hit.Kind == "transcript" && hit.SegmentIDs != "" {
		current.SegmentIDs = hit.SegmentIDs
		if _, err := current.ReadWindow(ctx, tx); err != nil {
			return err
		}
		if current.sourceRevision != hit.sourceRevision || current.EndMS != hit.EndMS || current.ChunkID != hit.ChunkID {
			return ErrResultInputsChanged
		}
		return nil
	}
	if hit.sourceRevision != ([sha256.Size]byte{}) {
		if hit.sourceRevision != knowledgeRevision(current.Snippet) {
			return ErrResultInputsChanged
		}
	} else if !strings.Contains(current.Snippet, strings.TrimSpace(strings.Trim(hit.Snippet, "…"))) {
		return ErrResultInputsChanged
	}
	return nil
}
