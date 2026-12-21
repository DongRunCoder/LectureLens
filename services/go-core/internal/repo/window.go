package repo

import (
	"context"
	"database/sql"
	"strings"
)

// ReadWindow validates every segment, including non-leading members of a dense hit.
func (h *KnowledgeHit) ReadWindow(ctx context.Context, tx *sql.Tx) (string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT k.raw_text,k.repaired_text,k.zh_translation,t.end_ms,COALESCE(t.chunk_id,'')
 FROM json_each(?) j JOIN transcript_knowledge k ON k.id=j.value
 JOIN transcript_segments t ON t.id=k.id WHERE k.lecture_id=? ORDER BY j.key`, h.SegmentIDs, h.LectureID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var parts []string
	for rows.Next() {
		var raw, alt, zh, chunk string
		var end int64
		if err := rows.Scan(&raw, &alt, &zh, &end, &chunk); err != nil {
			return "", err
		}
		if len(parts) == 0 {
			h.ChunkID = chunk
			h.StartMS = h.TimestampMS
		}
		h.EndMS = max(h.EndMS, end)
		text := strings.TrimSpace(alt)
		if text == "" {
			text = strings.TrimSpace(raw)
		}
		if zh != "" {
			text += " | " + strings.TrimSpace(zh)
		}
		parts = append(parts, text)
	}
	body := strings.Join(parts, "\n")
	h.sourceRevision = knowledgeRevision(body)
	return body, rows.Err()
}
