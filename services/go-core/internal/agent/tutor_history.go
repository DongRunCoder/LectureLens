package agent

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
)

const (
	tutorCompactionThreshold = 8
	tutorRecentMessages      = 4
	tutorExcerptMessages     = 4
	tutorOpeningBytes        = 16 * 1024 // Matches the tutor message endpoint body limit.
	tutorRecentMessageBytes  = 3 * 1024
	tutorExcerptBytes        = 512
	tutorUpdateMessages      = 4
	tutorUpdateMessageBytes  = 1024
)

type tutorPromptHistory struct {
	count             int
	opening           string
	summary           string
	constraintUpdates []string
	recent            []llm.ChatMessage
}

func (t *SocraticTutor) readTutorTurnContext(ctx context.Context, sessionID string) (TutorSession, tutorPromptHistory, error) {
	tx, err := t.store.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return TutorSession{}, tutorPromptHistory{}, err
	}
	defer tx.Rollback()
	session, err := readTutorSession(ctx, tx, sessionID)
	if err != nil {
		return TutorSession{}, tutorPromptHistory{}, err
	}
	history, err := readTutorPromptHistory(ctx, tx, sessionID)
	return session, history, err
}

func readTutorPromptHistory(ctx context.Context, tx *sql.Tx, sessionID string) (tutorPromptHistory, error) {
	var history tutorPromptHistory
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM tutor_messages WHERE session_id = ?`, sessionID).Scan(&history.count); err != nil {
		return history, err
	}
	if history.count == 0 {
		return history, nil
	}

	var firstID, firstContent string
	err := tx.QueryRowContext(ctx, `
		SELECT id, content FROM tutor_messages WHERE session_id = ? AND role = 'user' ORDER BY rowid LIMIT 1`, sessionID).
		Scan(&firstID, &firstContent)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return history, err
	}
	firstContent = clipTutorHistory(firstContent, tutorOpeningBytes)
	history.opening = firstContent

	// Assemble a bounded projection from original messages. Previously saved
	// summaries are display-only and can never be re-appended to the prompt.
	limit := tutorRecentMessages + tutorExcerptMessages
	rows, err := tx.QueryContext(ctx, `
		SELECT rowid, id, role, content FROM tutor_messages WHERE session_id = ? ORDER BY rowid DESC LIMIT ?`, sessionID, limit)
	if err != nil {
		return history, err
	}
	defer rows.Close()
	recentLimit := tutorRecentMessages
	if history.count < tutorCompactionThreshold {
		recentLimit = history.count
	}
	var excerpts []string
	var oldestSelectedRow int64
	for index := 0; rows.Next(); index++ {
		var id string
		var msg llm.ChatMessage
		if err := rows.Scan(&oldestSelectedRow, &id, &msg.Role, &msg.Content); err != nil {
			return history, err
		}
		if index < recentLimit {
			if id == firstID {
				// The original user message already appears in the recent window.
				msg.Content = firstContent
				history.opening = ""
			} else {
				msg.Content = clipTutorHistory(msg.Content, tutorRecentMessageBytes)
			}
			history.recent = append(history.recent, msg)
		} else if id != firstID {
			role := "导师"
			if msg.Role == "user" {
				role = "学生"
			}
			excerpts = append(excerpts, role+"："+clipTutorHistory(msg.Content, tutorExcerptBytes))
		}
	}
	slices.Reverse(history.recent)
	slices.Reverse(excerpts)
	history.summary = strings.Join(excerpts, "\n")
	if err := rows.Err(); err != nil {
		return history, err
	}
	if history.count > limit {
		history.constraintUpdates, err = readTutorConstraintUpdates(ctx, tx, sessionID, firstID, oldestSelectedRow)
	}
	return history, err
}

// Keep explicit changes from earlier student turns in chronological order. The
// anchor and the whole recent selection have separate representations.
func readTutorConstraintUpdates(ctx context.Context, tx *sql.Tx, sessionID, firstID string, before int64) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT content FROM tutor_messages
		WHERE session_id = ? AND role = 'user' AND rowid < ? AND id != ?
		  AND (content LIKE '%更正%' OR content LIKE '%修正约束%' OR content LIKE '%修改约束%'
		    OR content LIKE '%改用%' OR content LIKE '%不再%' OR content LIKE '%更新条件%'
		    OR content LIKE '%correction:%' OR content LIKE '%constraint update%'
		    OR content LIKE '%change the constraint%' OR content LIKE '%revised constraint%'
		    OR content LIKE '%instead of%' OR content LIKE '%from now on%')
		ORDER BY rowid DESC LIMIT ?`, sessionID, before, firstID, tutorUpdateMessages)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var updates []string
	for rows.Next() {
		var content string
		if err := rows.Scan(&content); err != nil {
			return nil, err
		}
		updates = append(updates, clipTutorHistory(content, tutorUpdateMessageBytes))
	}
	slices.Reverse(updates)
	return updates, rows.Err()
}

func clipTutorHistory(value string, budget int) string {
	if len(value) <= budget {
		return value
	}
	if strings.ContainsAny(value, "$") || strings.Contains(value, `\[`) || strings.Contains(value, `\(`) || strings.Contains(value, "\x60\x60\x60") {
		return "[long mathematical turn omitted]"
	}
	const omission = "\n…\n"
	keep := budget - len(omission)
	head, tail := keep/2, len(value)-(keep-keep/2)
	for !utf8.RuneStart(value[head]) {
		head--
	}
	for !utf8.RuneStart(value[tail]) {
		tail++
	}
	return value[:head] + omission + value[tail:]
}
