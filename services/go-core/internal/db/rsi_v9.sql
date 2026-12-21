CREATE TABLE rsi_cycle_baselines (
  cycle_id TEXT PRIMARY KEY REFERENCES rsi_cycles(id) ON DELETE CASCADE,
  base_skill_json TEXT NOT NULL DEFAULT '',
  revision_id TEXT NOT NULL DEFAULT '',
  previous_rule_id TEXT NOT NULL DEFAULT ''
);

-- The override and the approval are published by the same SQLite commit.
CREATE TABLE rsi_skill_heads (
  skill_id TEXT PRIMARY KEY,
  base_skill_json TEXT NOT NULL,
  revision_id TEXT NOT NULL,
  rule_id TEXT REFERENCES rsi_learned_rules(id)
);

UPDATE rsi_learned_rules SET active = 0
  WHERE rule_type = 'codeact_macro' OR (
    rule_type = 'bilingual_alias' AND NOT EXISTS (
      SELECT 1 FROM courses WHERE courses.id = rsi_learned_rules.scope_key
    )
  );

CREATE TRIGGER rsi_retire_course_aliases AFTER DELETE ON courses
BEGIN
  UPDATE rsi_learned_rules SET active = 0
    WHERE rule_type = 'bilingual_alias' AND scope_key = OLD.id;
END;
