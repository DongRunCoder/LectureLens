CREATE INDEX IF NOT EXISTS audio_chunks_asr_queue
  ON audio_chunks (asr_status, asr_retry_at_ms, created_at, lecture_id, seq_index)
  WHERE asr_status IN ('saved', 'pending_offline');
