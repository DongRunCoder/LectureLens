CREATE TABLE IF NOT EXISTS workflow_runs (
 id TEXT PRIMARY KEY,
 course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
 status TEXT NOT NULL, generation INTEGER NOT NULL DEFAULT 1,
 request_json TEXT NOT NULL, approval_json TEXT NOT NULL DEFAULT '',
 max_cost_usd REAL NOT NULL, max_llm_calls INTEGER NOT NULL,
 cost_usd REAL NOT NULL DEFAULT 0, llm_calls INTEGER NOT NULL DEFAULT 0,
 exam_id TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_workflow_course ON workflow_runs(course_id,created_at);
CREATE TABLE IF NOT EXISTS workflow_steps (
 id INTEGER PRIMARY KEY, run_id TEXT NOT NULL REFERENCES workflow_runs(id) ON DELETE CASCADE,
 step TEXT NOT NULL, question_index INTEGER NOT NULL, attempt INTEGER NOT NULL,
 input_summary TEXT NOT NULL, output_json TEXT NOT NULL, latency_ms INTEGER NOT NULL,
 tokens INTEGER NOT NULL, cost_usd REAL NOT NULL, trace_id TEXT NOT NULL,
 created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
 UNIQUE(run_id,step,question_index,attempt)
);
