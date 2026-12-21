CREATE TABLE mock_exam_variants (
  id TEXT PRIMARY KEY,
  mock_exam_id TEXT NOT NULL REFERENCES mock_exams(id) ON DELETE CASCADE,
  source_question_id TEXT NOT NULL,
  question_json TEXT NOT NULL,
  rubric_json TEXT NOT NULL,
  generated_ai INTEGER NOT NULL CHECK (generated_ai IN (0, 1))
);

CREATE INDEX idx_mock_exam_variants_exam ON mock_exam_variants(mock_exam_id);
