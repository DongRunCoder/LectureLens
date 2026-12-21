-- Store suggestions separately from actual learning evidence. Cluster IDs are
-- regenerated on analysis, so hints are anchored to courses and local topics.
CREATE TABLE cross_course_transfer_hints (
  source_course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
  source_topic_key TEXT NOT NULL,
  source_topic TEXT NOT NULL,
  target_course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
  target_topic_key TEXT NOT NULL,
  target_topic TEXT NOT NULL,
  created_at TEXT NOT NULL,
  PRIMARY KEY (source_course_id, source_topic_key, target_course_id, target_topic_key),
  CHECK (source_course_id <> target_course_id)
);

CREATE INDEX idx_transfer_hints_target ON cross_course_transfer_hints(target_course_id);
