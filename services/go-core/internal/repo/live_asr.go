package repo

import "context"

func (r *Repository) PriorAudioSentenceEnd(ctx context.Context, chunk AudioChunk) (int64, error) {
	var end int64
	err := r.store.DB().QueryRowContext(ctx, `
		SELECT COALESCE(MAX(t.end_ms), 0) FROM transcript_segments t
		JOIN audio_chunks a ON a.id = t.chunk_id AND a.lecture_id = t.lecture_id
		WHERE t.lecture_id = ? AND a.seq_index < ? AND t.start_ms < ? AND t.end_ms > ?`,
		chunk.LectureID, chunk.SeqIndex, chunk.StartMS, chunk.StartMS).Scan(&end)
	return end, err
}

func (r *Repository) HasAudioThrough(ctx context.Context, first AudioChunk, end int64) (bool, error) {
	rows, err := r.store.DB().QueryContext(ctx, `SELECT seq_index, start_ms, end_ms FROM audio_chunks
		WHERE lecture_id = ? AND seq_index > ? AND start_ms < ? ORDER BY seq_index`, first.LectureID, first.SeqIndex, end)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	through, seq := first.EndMS, first.SeqIndex
	for rows.Next() {
		var next int
		var start, stop int64
		if err := rows.Scan(&next, &start, &stop); err != nil {
			return false, err
		}
		if next != seq+1 || start != through || stop <= through {
			break
		}
		through, seq = stop, next
		if through >= end {
			return true, nil
		}
	}
	return through >= end, rows.Err()
}
