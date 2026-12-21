CREATE TABLE IF NOT EXISTS agent_traces (
 id INTEGER PRIMARY KEY,
 run_id TEXT REFERENCES agent_runs(id) ON DELETE CASCADE,
 feature TEXT NOT NULL, course_id TEXT NOT NULL DEFAULT '',
 context_budget_json TEXT NOT NULL DEFAULT '{}',
 prompt_tokens INTEGER NOT NULL DEFAULT 0,
 cache_hit_ratio REAL NOT NULL DEFAULT 0,
 provider_route_json TEXT NOT NULL DEFAULT '{}',
 created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_agent_traces_run ON agent_traces(run_id,id);
