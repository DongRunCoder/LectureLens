ALTER TABLE tutor_session_completions ADD COLUMN self_assessment TEXT NOT NULL DEFAULT ''
  CHECK (self_assessment IN ('', 'understood', 'still_confused', 'partial'));
