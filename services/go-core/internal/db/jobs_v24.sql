CREATE UNIQUE INDEX IF NOT EXISTS jobs_active_dedupe ON jobs(dedupe_key)
 WHERE dedupe_key IS NOT NULL AND state IN ('queued','running','paused','awaiting_confirmation');
CREATE INDEX IF NOT EXISTS jobs_due ON jobs(job_type,state,retry_at_ms,lease_until_ms,created_at);
UPDATE jobs SET state='paused', error_code='interrupted'
 WHERE state='running' AND job_type NOT IN ('document_ocr','ppt_repair') AND dedupe_key IS NULL;
