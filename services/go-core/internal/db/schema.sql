CREATE TABLE IF NOT EXISTS schema_migrations (
  version INTEGER PRIMARY KEY,
  applied_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS courses (
  id TEXT PRIMARY KEY,
  code TEXT NOT NULL,
  title TEXT NOT NULL,
  term TEXT NOT NULL DEFAULT '',
  language_pair TEXT NOT NULL DEFAULT 'en-zh',
  syllabus_summary TEXT NOT NULL DEFAULT '',
  skill_id TEXT NOT NULL DEFAULT 'general-academic',
  canvas_course_id TEXT NOT NULL DEFAULT '',
  canvas_synced_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS lectures (
  id TEXT PRIMARY KEY,
  course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
  title TEXT NOT NULL,
  source_type TEXT NOT NULL DEFAULT 'live',
  status TEXT NOT NULL DEFAULT 'created',
  duration_ms INTEGER NOT NULL DEFAULT 0,
  audio_auto_delete INTEGER NOT NULL DEFAULT 0,
  summary_markdown TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS audio_chunks (
  id TEXT PRIMARY KEY,
  lecture_id TEXT NOT NULL REFERENCES lectures(id) ON DELETE CASCADE,
  seq_index INTEGER NOT NULL,
  start_ms INTEGER NOT NULL,
  end_ms INTEGER NOT NULL,
  file_path TEXT NOT NULL,
  asr_status TEXT NOT NULL DEFAULT 'pending',
  sha256 TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  UNIQUE(lecture_id, seq_index)
);

CREATE TABLE IF NOT EXISTS documents (
  id TEXT PRIMARY KEY,
  course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
  lecture_id TEXT REFERENCES lectures(id) ON DELETE SET NULL,
  doc_type TEXT NOT NULL,
  title TEXT NOT NULL,
  year_term TEXT NOT NULL DEFAULT '',
  file_path TEXT NOT NULL,
  sha256 TEXT NOT NULL,
  page_count INTEGER NOT NULL DEFAULT 0,
  parse_status TEXT NOT NULL DEFAULT 'pending',
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS document_pages (
  id TEXT PRIMARY KEY,
  document_id TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
  page_no INTEGER NOT NULL,
  raw_text TEXT NOT NULL DEFAULT '',
  enhanced_markdown TEXT NOT NULL DEFAULT '',
  needs_vision INTEGER NOT NULL DEFAULT 0,
  vision_status TEXT NOT NULL DEFAULT 'none',
  keywords_json TEXT NOT NULL DEFAULT '[]',
  UNIQUE(document_id, page_no)
);

CREATE TABLE IF NOT EXISTS transcript_segments (
  id TEXT PRIMARY KEY,
  lecture_id TEXT NOT NULL REFERENCES lectures(id) ON DELETE CASCADE,
  chunk_id TEXT REFERENCES audio_chunks(id) ON DELETE SET NULL,
  seq_index INTEGER NOT NULL,
  start_ms INTEGER NOT NULL,
  end_ms INTEGER NOT NULL,
  raw_text TEXT NOT NULL,
  repaired_text TEXT NOT NULL DEFAULT '',
  zh_translation TEXT NOT NULL DEFAULT '',
  slide_page_id TEXT REFERENCES document_pages(id) ON DELETE SET NULL,
  repair_diff_json TEXT NOT NULL DEFAULT '[]',
  repair_confidence REAL NOT NULL DEFAULT 1.0,
  is_user_verified INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS snapshots (
  id TEXT PRIMARY KEY,
  lecture_id TEXT NOT NULL REFERENCES lectures(id) ON DELETE CASCADE,
  timestamp_ms INTEGER NOT NULL,
  image_path TEXT NOT NULL,
  ocr_markdown TEXT NOT NULL DEFAULT '',
  parse_source TEXT NOT NULL DEFAULT 'pending',
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS bookmarks (
  id TEXT PRIMARY KEY,
  lecture_id TEXT NOT NULL REFERENCES lectures(id) ON DELETE CASCADE,
  tag TEXT NOT NULL,
  timestamp_ms INTEGER NOT NULL,
  note TEXT NOT NULL DEFAULT '',
  snapshot_id TEXT REFERENCES snapshots(id) ON DELETE SET NULL,
  resolved INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS glossary_terms (
  id TEXT PRIMARY KEY,
  course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
  term_en TEXT NOT NULL,
  term_zh TEXT NOT NULL DEFAULT '',
  explanation TEXT NOT NULL DEFAULT '',
  phonetic_hint TEXT NOT NULL DEFAULT '',
  frequency INTEGER NOT NULL DEFAULT 1,
  UNIQUE(course_id, term_en)
);

CREATE TABLE IF NOT EXISTS exam_items (
  id TEXT PRIMARY KEY,
  course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
  document_id TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
  question_no TEXT NOT NULL,
  topic_tags_json TEXT NOT NULL DEFAULT '[]',
  question_type TEXT NOT NULL DEFAULT '',
  weight_score REAL NOT NULL DEFAULT 1.0,
  extracted_stem TEXT NOT NULL DEFAULT '',
  source_ref TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS exam_analyses (
  id TEXT PRIMARY KEY,
  course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
  heatmap_json TEXT NOT NULL DEFAULT '{}',
  professor_profile_json TEXT NOT NULL DEFAULT '{}',
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS mock_exams (
  id TEXT PRIMARY KEY,
  course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
  title TEXT NOT NULL,
  questions_json TEXT NOT NULL DEFAULT '[]',
  rubric_json TEXT NOT NULL DEFAULT '[]',
  answers_json TEXT NOT NULL DEFAULT '{}',
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS jobs (
  id TEXT PRIMARY KEY,
  job_type TEXT NOT NULL,
  target_id TEXT NOT NULL,
  state TEXT NOT NULL DEFAULT 'queued',
  progress_current INTEGER NOT NULL DEFAULT 0,
  progress_total INTEGER NOT NULL DEFAULT 0,
  checkpoint_json TEXT NOT NULL DEFAULT '{}',
  error_code TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS api_usage_logs (
  id TEXT PRIMARY KEY,
  provider TEXT NOT NULL,
  model TEXT NOT NULL,
  feature_tag TEXT NOT NULL,
  course_id TEXT NOT NULL DEFAULT '',
  lecture_id TEXT NOT NULL DEFAULT '',
  prompt_tokens INTEGER NOT NULL DEFAULT 0,
  cache_hit_tokens INTEGER NOT NULL DEFAULT 0,
  completion_tokens INTEGER NOT NULL DEFAULT 0,
  reasoning_tokens INTEGER NOT NULL DEFAULT 0,
  audio_seconds REAL NOT NULL DEFAULT 0,
  estimated_cost REAL NOT NULL DEFAULT 0,
  currency TEXT NOT NULL DEFAULT 'USD',
  latency_ms INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'ok',
  created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_lectures_course ON lectures(course_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_segments_lecture_time ON transcript_segments(lecture_id, start_ms);
CREATE INDEX IF NOT EXISTS idx_bookmarks_lecture_time ON bookmarks(lecture_id, timestamp_ms);
CREATE INDEX IF NOT EXISTS idx_jobs_state ON jobs(state, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_usage_created ON api_usage_logs(created_at DESC, provider);

CREATE TABLE IF NOT EXISTS topic_mastery (
  id TEXT PRIMARY KEY,
  course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
  topic TEXT NOT NULL,
  mastery_score REAL NOT NULL DEFAULT 0.45,
  status TEXT NOT NULL DEFAULT 'learning',
  manual_override TEXT NOT NULL DEFAULT '',
  attempts INTEGER NOT NULL DEFAULT 0,
  correct_count INTEGER NOT NULL DEFAULT 0,
  partial_count INTEGER NOT NULL DEFAULT 0,
  wrong_count INTEGER NOT NULL DEFAULT 0,
  consecutive_correct INTEGER NOT NULL DEFAULT 0,
  error_patterns_json TEXT NOT NULL DEFAULT '[]',
  fsrs_stability REAL NOT NULL DEFAULT 1.5,
  fsrs_difficulty REAL NOT NULL DEFAULT 5.0,
  fsrs_lapses INTEGER NOT NULL DEFAULT 0,
  next_review_at TEXT NOT NULL DEFAULT '',
  retrievability REAL NOT NULL DEFAULT 0.9,
  last_practiced_at TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL,
  UNIQUE(course_id, topic)
);

CREATE TABLE IF NOT EXISTS practice_attempts (
  id TEXT PRIMARY KEY,
  course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
  mock_exam_id TEXT NOT NULL REFERENCES mock_exams(id) ON DELETE CASCADE,
  question_id TEXT NOT NULL,
  topic_tags_json TEXT NOT NULL DEFAULT '[]',
  user_answer TEXT NOT NULL DEFAULT '',
  grading_mode TEXT NOT NULL DEFAULT 'self',
  outcome TEXT NOT NULL,
  score REAL NOT NULL DEFAULT 0,
  error_pattern TEXT NOT NULL DEFAULT '',
  ai_feedback TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_mastery_course ON topic_mastery(course_id, mastery_score ASC);
CREATE INDEX IF NOT EXISTS idx_attempts_exam ON practice_attempts(mock_exam_id, created_at DESC);

CREATE VIRTUAL TABLE IF NOT EXISTS transcript_fts USING fts5(
  segment_id UNINDEXED,
  lecture_id UNINDEXED,
  raw_text,
  repaired_text,
  zh_translation
);

CREATE VIRTUAL TABLE IF NOT EXISTS document_pages_fts USING fts5(
  page_id UNINDEXED,
  document_id UNINDEXED,
  raw_text,
  enhanced_markdown
);

-- Schema v3: Agentic RAG, Concept Graph, Socratic Tutor, Cognitive Memory, AgentOps Tracing, Evals, Canvas MCP
CREATE TABLE IF NOT EXISTS knowledge_embeddings (
  id TEXT PRIMARY KEY,
  course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
  source_type TEXT NOT NULL,
  source_id TEXT NOT NULL,
  citation TEXT NOT NULL,
  title TEXT NOT NULL DEFAULT '',
  content_text TEXT NOT NULL,
  content_sha256 TEXT NOT NULL,
  model TEXT NOT NULL,
  dimensions INTEGER NOT NULL DEFAULT 0,
  vector_blob BLOB NOT NULL,
  page_no INTEGER NOT NULL DEFAULT 0,
  lecture_id TEXT NOT NULL DEFAULT '',
  timestamp_ms INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  UNIQUE(source_type, source_id, model)
);

CREATE TABLE IF NOT EXISTS concept_nodes (
  id TEXT PRIMARY KEY,
  course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  canonical_key TEXT NOT NULL,
  summary_zh TEXT NOT NULL DEFAULT '',
  source_refs_json TEXT NOT NULL DEFAULT '[]',
  updated_at TEXT NOT NULL,
  UNIQUE(course_id, canonical_key)
);

CREATE TABLE IF NOT EXISTS concept_edges (
  id TEXT PRIMARY KEY,
  course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
  from_node_id TEXT NOT NULL REFERENCES concept_nodes(id) ON DELETE CASCADE,
  to_node_id TEXT NOT NULL REFERENCES concept_nodes(id) ON DELETE CASCADE,
  relation TEXT NOT NULL DEFAULT 'prerequisite',
  evidence TEXT NOT NULL DEFAULT '',
  confidence REAL NOT NULL DEFAULT 0.8,
  created_at TEXT NOT NULL,
  UNIQUE(course_id, from_node_id, to_node_id, relation)
);

CREATE TABLE IF NOT EXISTS tutor_sessions (
  id TEXT PRIMARY KEY,
  course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
  lecture_id TEXT NOT NULL DEFAULT '',
  topic TEXT NOT NULL DEFAULT '',
  skill_id TEXT NOT NULL DEFAULT 'general-academic',
  mode TEXT NOT NULL DEFAULT 'socratic',
  hint_level INTEGER NOT NULL DEFAULT 0,
  compacted_summary TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'active',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS tutor_messages (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL REFERENCES tutor_sessions(id) ON DELETE CASCADE,
  role TEXT NOT NULL,
  content TEXT NOT NULL,
  hint_level INTEGER NOT NULL DEFAULT 0,
  citations_json TEXT NOT NULL DEFAULT '[]',
  verification_json TEXT NOT NULL DEFAULT '{}',
  trace_run_id TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS user_memory_items (
  id TEXT PRIMARY KEY,
  course_id TEXT NOT NULL DEFAULT '',
  category TEXT NOT NULL,
  content TEXT NOT NULL,
  evidence_count INTEGER NOT NULL DEFAULT 1,
  confidence REAL NOT NULL DEFAULT 0.75,
  last_seen_at TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS agent_runs (
  id TEXT PRIMARY KEY,
  agent_type TEXT NOT NULL,
  course_id TEXT NOT NULL DEFAULT '',
  skill_id TEXT NOT NULL DEFAULT '',
  input_summary TEXT NOT NULL DEFAULT '',
  output_summary TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'running',
  total_steps INTEGER NOT NULL DEFAULT 0,
  total_tokens INTEGER NOT NULL DEFAULT 0,
  cache_hit_tokens INTEGER NOT NULL DEFAULT 0,
  estimated_cost REAL NOT NULL DEFAULT 0,
  latency_ms INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS agent_spans (
  id TEXT PRIMARY KEY,
  run_id TEXT NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
  parent_span_id TEXT NOT NULL DEFAULT '',
  seq_index INTEGER NOT NULL DEFAULT 0,
  span_type TEXT NOT NULL,
  name TEXT NOT NULL,
  input_json TEXT NOT NULL DEFAULT '{}',
  output_json TEXT NOT NULL DEFAULT '{}',
  status TEXT NOT NULL DEFAULT 'ok',
  tokens INTEGER NOT NULL DEFAULT 0,
  latency_ms INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS eval_runs (
  id TEXT PRIMARY KEY,
  suite_name TEXT NOT NULL,
  mode TEXT NOT NULL,
  label TEXT NOT NULL DEFAULT '',
  skill_id TEXT NOT NULL DEFAULT '',
  model TEXT NOT NULL DEFAULT '',
  overall_score REAL NOT NULL DEFAULT 0,
  metrics_json TEXT NOT NULL DEFAULT '{}',
  cases_json TEXT NOT NULL DEFAULT '[]',
  total_cost REAL NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS canvas_connections (
  id TEXT PRIMARY KEY,
  base_url TEXT NOT NULL DEFAULT '',
  mode TEXT NOT NULL DEFAULT 'demo',
  last_sync_at TEXT NOT NULL DEFAULT '',
  sync_summary_json TEXT NOT NULL DEFAULT '{}',
  updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_embeddings_course ON knowledge_embeddings(course_id, model);
CREATE INDEX IF NOT EXISTS idx_concept_nodes_course ON concept_nodes(course_id, canonical_key);
CREATE INDEX IF NOT EXISTS idx_concept_edges_course ON concept_edges(course_id, to_node_id);
CREATE INDEX IF NOT EXISTS idx_tutor_sessions_course ON tutor_sessions(course_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_tutor_messages_session ON tutor_messages(session_id, created_at ASC);
CREATE INDEX IF NOT EXISTS idx_user_memory_course ON user_memory_items(course_id, last_seen_at DESC);
CREATE INDEX IF NOT EXISTS idx_agent_runs_created ON agent_runs(created_at DESC, agent_type);
CREATE INDEX IF NOT EXISTS idx_agent_spans_run ON agent_spans(run_id, seq_index ASC);
CREATE INDEX IF NOT EXISTS idx_eval_runs_created ON eval_runs(created_at DESC, suite_name);

-- Schema v4: Cross-Course Shared Knowledge & Study ROI + Bounded Eval-Gated RSI
CREATE TABLE IF NOT EXISTS cross_course_clusters (
  id TEXT PRIMARY KEY,
  canonical_name TEXT NOT NULL,
  essence_zh TEXT NOT NULL DEFAULT '',
  bridge_type TEXT NOT NULL DEFAULT 'exact_same',
  course_count INTEGER NOT NULL DEFAULT 0,
  roi_score REAL NOT NULL DEFAULT 0,
  total_exam_weight REAL NOT NULL DEFAULT 0,
  unlock_count INTEGER NOT NULL DEFAULT 0,
  transfer_ready INTEGER NOT NULL DEFAULT 0,
  notation_map_json TEXT NOT NULL DEFAULT '[]',
  transfer_tip_zh TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS cross_course_members (
  id TEXT PRIMARY KEY,
  cluster_id TEXT NOT NULL REFERENCES cross_course_clusters(id) ON DELETE CASCADE,
  course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
  course_code TEXT NOT NULL DEFAULT '',
  course_title TEXT NOT NULL DEFAULT '',
  concept_node_id TEXT NOT NULL DEFAULT '',
  local_name TEXT NOT NULL,
  exam_weight REAL NOT NULL DEFAULT 0,
  mastery_score REAL NOT NULL DEFAULT 0.45,
  mastery_status TEXT NOT NULL DEFAULT 'learning',
  due_for_review INTEGER NOT NULL DEFAULT 0,
  retrievability REAL NOT NULL DEFAULT 0.9,
  similarity REAL NOT NULL DEFAULT 1.0,
  source_refs_json TEXT NOT NULL DEFAULT '[]',
  UNIQUE(cluster_id, course_id, local_name)
);

CREATE TABLE IF NOT EXISTS rsi_cycles (
  id TEXT PRIMARY KEY,
  target_type TEXT NOT NULL,
  target_id TEXT NOT NULL DEFAULT '',
  mode TEXT NOT NULL DEFAULT 'offline',
  max_generations INTEGER NOT NULL DEFAULT 3,
  generations_run INTEGER NOT NULL DEFAULT 0,
  baseline_score REAL NOT NULL DEFAULT 0,
  best_score REAL NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'running',
  summary_zh TEXT NOT NULL DEFAULT '',
  cost_usd REAL NOT NULL DEFAULT 0,
  budget_cap_usd REAL NOT NULL DEFAULT 0.05,
  trace_run_id TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS rsi_candidates (
  id TEXT PRIMARY KEY,
  cycle_id TEXT NOT NULL REFERENCES rsi_cycles(id) ON DELETE CASCADE,
  generation INTEGER NOT NULL DEFAULT 1,
  hypothesis_zh TEXT NOT NULL DEFAULT '',
  patch_diff TEXT NOT NULL DEFAULT '',
  candidate_payload_json TEXT NOT NULL DEFAULT '{}',
  eval_run_id TEXT NOT NULL DEFAULT '',
  score_before REAL NOT NULL DEFAULT 0,
  score_after REAL NOT NULL DEFAULT 0,
  safety_passed INTEGER NOT NULL DEFAULT 0,
  decision TEXT NOT NULL DEFAULT 'rejected',
  decision_reason TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS rsi_learned_rules (
  id TEXT PRIMARY KEY,
  rule_type TEXT NOT NULL,
  scope_key TEXT NOT NULL DEFAULT '',
  version INTEGER NOT NULL DEFAULT 1,
  active INTEGER NOT NULL DEFAULT 1,
  title TEXT NOT NULL DEFAULT '',
  payload_json TEXT NOT NULL DEFAULT '{}',
  previous_payload_json TEXT NOT NULL DEFAULT '{}',
  source_cycle_id TEXT NOT NULL DEFAULT '',
  source_candidate_id TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_cross_clusters_roi ON cross_course_clusters(roi_score DESC);
CREATE INDEX IF NOT EXISTS idx_cross_members_cluster ON cross_course_members(cluster_id, course_id);
CREATE INDEX IF NOT EXISTS idx_rsi_cycles_created ON rsi_cycles(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_rsi_candidates_cycle ON rsi_candidates(cycle_id, generation ASC);
CREATE INDEX IF NOT EXISTS idx_rsi_rules_active ON rsi_learned_rules(rule_type, active, created_at DESC);
