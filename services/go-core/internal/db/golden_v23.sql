CREATE TABLE IF NOT EXISTS eval_golden_cases (
 id TEXT PRIMARY KEY, course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
 skill_id TEXT NOT NULL, source_kind TEXT NOT NULL, source_id TEXT NOT NULL DEFAULT '',
 input_context TEXT NOT NULL, expected_citations TEXT NOT NULL DEFAULT '[]',
 expected_tool_calls TEXT NOT NULL DEFAULT '[]', expected_scalar_or_rubric TEXT NOT NULL,
 created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_eval_golden_skill ON eval_golden_cases(skill_id,id);
ALTER TABLE eval_runs ADD COLUMN trajectory_scores_json TEXT NOT NULL DEFAULT '{}';
