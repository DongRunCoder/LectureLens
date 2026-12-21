package crosscourse

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/memory"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

var ErrTransferSourceNotReady = errors.New("cross-course transfer source needs current mastery")

type TransferHint struct {
	SourceCourseID   string `json:"source_course_id"`
	SourceCourseCode string `json:"source_course_code"`
	SourceTopic      string `json:"source_topic"`
	TargetCourseID   string `json:"target_course_id"`
	TargetCourseCode string `json:"target_course_code"`
	TargetTopic      string `json:"target_topic"`
	CreatedAt        string `json:"created_at"`
}

type SoftTransferResult struct {
	ClusterID      string         `json:"cluster_id"`
	SourceCourseID string         `json:"source_course_id"`
	TransferHints  []TransferHint `json:"transfer_hints"`
	CreatedCount   int            `json:"created_count"`
	NoteZh         string         `json:"note_zh"`
}

type transferTopic struct{ courseID, key string }

func topicForTransfer(courseID, localName string) transferTopic {
	return transferTopic{courseID, strings.ToLower(strings.TrimSpace(localName))}
}

// SaveTransferHints snapshots the available source evidence and stores advice for
// the related topics. Study evidence remains owned by practice and tutoring.
func (a *Analyzer) SaveTransferHints(ctx context.Context, clusterID, sourceCourseID string) (SoftTransferResult, error) {
	if strings.TrimSpace(sourceCourseID) == "" {
		return SoftTransferResult{}, repo.ErrInvalidInput
	}
	result := SoftTransferResult{ClusterID: clusterID, SourceCourseID: sourceCourseID, TransferHints: []TransferHint{}}
	err := a.store.WriteTx(ctx, func(tx *sql.Tx) error {
		members, err := findTransferMembers(ctx, tx, clusterID)
		if err != nil {
			return err
		}
		var source ClusterMember
		for _, member := range members {
			if member.CourseID == sourceCourseID {
				if source.CourseID != "" {
					return repo.ErrInvalidInput
				}
				source = member
			}
		}
		if source.CourseID == "" || len(members) < 2 {
			return repo.ErrNotFound
		}
		now := time.Now().UTC()
		if err := checkTransferSource(ctx, tx, source, now); err != nil {
			return err
		}
		sourceKey := topicForTransfer(source.CourseID, source.LocalName)
		for _, target := range members {
			if target.CourseID == source.CourseID {
				continue
			}
			targetKey := topicForTransfer(target.CourseID, target.LocalName)
			write, err := tx.ExecContext(ctx, `INSERT INTO cross_course_transfer_hints
				(source_course_id, source_topic_key, source_topic, target_course_id, target_topic_key, target_topic, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (source_course_id, source_topic_key, target_course_id, target_topic_key) DO NOTHING`,
				source.CourseID, sourceKey.key, source.LocalName, target.CourseID, targetKey.key, target.LocalName,
				now.Format(time.RFC3339Nano))
			if err != nil {
				return err
			}
			count, err := write.RowsAffected()
			if err != nil {
				return err
			}
			result.CreatedCount += int(count)
		}
		hints, err := readTransferHints(ctx, tx, source.CourseID)
		if err != nil {
			return err
		}
		result.TransferHints = hintsForMembers(members, hints)
		return nil
	})
	if err != nil {
		return SoftTransferResult{}, err
	}
	if result.CreatedCount == 0 {
		result.NoteZh = "当前课程的迁移提示已保存。可以到目标课做一道快检。"
	} else {
		result.NoteZh = fmt.Sprintf("已保存 %d 条跨课迁移提示。可以到目标课做一道快检。", result.CreatedCount)
	}
	return result, nil
}

func findTransferMembers(ctx context.Context, tx *sql.Tx, clusterID string) ([]ClusterMember, error) {
	rows, err := tx.QueryContext(ctx, `SELECT course_id, local_name FROM cross_course_members WHERE cluster_id = ?`, clusterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var members []ClusterMember
	for rows.Next() {
		var member ClusterMember
		if err := rows.Scan(&member.CourseID, &member.LocalName); err != nil {
			return nil, err
		}
		members = append(members, member)
	}
	return members, rows.Err()
}

func checkTransferSource(ctx context.Context, tx *sql.Tx, source ClusterMember, now time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT topic, status, fsrs_stability, fsrs_difficulty, fsrs_lapses, last_practiced_at, next_review_at
		FROM topic_mastery WHERE course_id = ? ORDER BY topic = ? DESC, updated_at DESC, id`, source.CourseID, source.LocalName)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var topic, status, last, next string
		var stability, difficulty float64
		var lapses int
		if err := rows.Scan(&topic, &status, &stability, &difficulty, &lapses, &last, &next); err != nil {
			return err
		}
		if !strings.EqualFold(strings.TrimSpace(topic), strings.TrimSpace(source.LocalName)) {
			continue
		}
		if status != "mastered" || memory.EvaluateCurrentFSRS(stability, difficulty, lapses, last, next, now).DueForReview {
			return ErrTransferSourceNotReady
		}
		return nil
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return ErrTransferSourceNotReady
}

type transferHintReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readTransferHints(ctx context.Context, reader transferHintReader, sourceCourseID string) (map[transferTopic][]TransferHint, error) {
	query := `SELECT h.source_course_id, source.code, h.source_topic, h.target_course_id, target.code, h.target_topic, h.created_at
		FROM cross_course_transfer_hints h
		JOIN courses source ON source.id = h.source_course_id JOIN courses target ON target.id = h.target_course_id`
	var args []any
	if sourceCourseID != "" {
		query += ` WHERE h.source_course_id = ?`
		args = append(args, sourceCourseID)
	}
	rows, err := reader.QueryContext(ctx, query+` ORDER BY source.code, h.source_topic_key, target.code, h.target_topic_key`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hints := make(map[transferTopic][]TransferHint)
	for rows.Next() {
		var hint TransferHint
		if err := rows.Scan(&hint.SourceCourseID, &hint.SourceCourseCode, &hint.SourceTopic, &hint.TargetCourseID,
			&hint.TargetCourseCode, &hint.TargetTopic, &hint.CreatedAt); err != nil {
			return nil, err
		}
		key := topicForTransfer(hint.SourceCourseID, hint.SourceTopic)
		hints[key] = append(hints[key], hint)
	}
	return hints, rows.Err()
}

func hintsForMembers(members []ClusterMember, hints map[transferTopic][]TransferHint) []TransferHint {
	keys := make(map[transferTopic]bool, len(members))
	for _, member := range members {
		keys[topicForTransfer(member.CourseID, member.LocalName)] = true
	}
	result := make([]TransferHint, 0)
	for _, member := range members {
		for _, hint := range hints[topicForTransfer(member.CourseID, member.LocalName)] {
			if keys[topicForTransfer(hint.TargetCourseID, hint.TargetTopic)] {
				result = append(result, hint)
			}
		}
	}
	return result
}
