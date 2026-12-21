CREATE TABLE tutor_session_completions (
  session_id TEXT PRIMARY KEY REFERENCES tutor_sessions(id) ON DELETE CASCADE,
  evolved_topic_json TEXT NOT NULL,
  memory_id TEXT REFERENCES user_memory_items(id) ON DELETE SET NULL
);

CREATE INDEX idx_tutor_session_completions_memory ON tutor_session_completions(memory_id);
