ALTER TABLE practice_attempts
  ADD COLUMN codeact_status TEXT NOT NULL DEFAULT ''
  CHECK (codeact_status IN ('', 'matched', 'mismatched', 'unavailable', 'not_applicable'));
