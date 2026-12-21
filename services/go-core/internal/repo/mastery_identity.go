package repo

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// masteryTopicKey folds conventional topic labels while preserving case in
// single-letter variables and symbolic expressions.
func masteryTopicKey(topic string) string {
	key := strings.Join(strings.Fields(topic), " ")
	letters := 0
	for _, ch := range key {
		switch {
		case ch >= 'A' && ch <= 'Z', ch >= 'a' && ch <= 'z':
			letters++
		case ch == ' ', ch == '-':
		default:
			return key
		}
	}
	if letters >= 3 {
		return strings.ToLower(key)
	}
	return key
}

func masteryTopicAliases(terms []GlossaryTerm) map[string]string {
	neighbors := make(map[string]map[string]bool)
	for _, term := range terms {
		a, b := masteryTopicKey(term.TermEn), masteryTopicKey(term.TermZh)
		if a == "" || b == "" || a == b {
			continue
		}
		if neighbors[a] == nil {
			neighbors[a] = make(map[string]bool)
		}
		if neighbors[b] == nil {
			neighbors[b] = make(map[string]bool)
		}
		neighbors[a][b], neighbors[b][a] = true, true
	}
	aliases := make(map[string]string)
	for a, others := range neighbors {
		if len(others) != 1 {
			continue
		}
		for b := range others {
			if len(neighbors[b]) == 1 {
				aliases[a] = min(a, b)
			}
		}
	}
	return aliases
}

func normalizedMasteryKey(topic string, aliases map[string]string) string {
	key := masteryTopicKey(topic)
	if canonical := aliases[key]; canonical != "" {
		return canonical
	}
	return key
}

// MasteryTopicKeyForCourse shares topic matching across writes and generated
// study views. Existing competing rows keep their exact identities.
func (r *Repository) MasteryTopicKeyForCourse(ctx context.Context, courseID string, current []TopicMastery) (func(string) string, error) {
	terms, err := r.ListCourseGlossary(ctx, courseID)
	if err != nil {
		return nil, err
	}
	aliases := masteryTopicAliases(terms)
	families := make(map[string]int)
	for _, row := range current {
		families[normalizedMasteryKey(row.Topic, aliases)]++
	}
	return func(topic string) string {
		key := normalizedMasteryKey(topic, aliases)
		if families[key] > 1 {
			return strings.TrimSpace(topic)
		}
		return key
	}, nil
}

func resolveStoredMasteryTopic(ctx context.Context, tx *sql.Tx, courseID, topic string) (string, error) {
	terms, err := listCourseGlossary(ctx, tx, courseID)
	if err != nil {
		return "", err
	}
	aliases := masteryTopicAliases(terms)
	rows, err := tx.QueryContext(ctx, "SELECT topic FROM topic_mastery WHERE course_id = ?", courseID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var byName, byAlias []string
	for rows.Next() {
		var saved string
		if err := rows.Scan(&saved); err != nil {
			return "", err
		}
		if saved == topic {
			return saved, nil
		}
		if masteryTopicKey(saved) == masteryTopicKey(topic) {
			byName = append(byName, saved)
		}
		if normalizedMasteryKey(saved, aliases) == normalizedMasteryKey(topic, aliases) {
			byAlias = append(byAlias, saved)
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	switch {
	case len(byName) == 1:
		return byName[0], nil
	case len(byAlias) == 1:
		return byAlias[0], nil
	case len(byAlias) > 1:
		return "", fmt.Errorf("%w: competing mastery records for topic", ErrInvalidInput)
	default:
		return topic, nil
	}
}
