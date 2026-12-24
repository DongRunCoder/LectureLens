CREATE INDEX IF NOT EXISTS repair_job_lookup ON jobs(job_type,target_id,updated_at DESC);
CREATE TRIGGER IF NOT EXISTS media_original_deletion AFTER DELETE ON media_imports BEGIN
 INSERT OR IGNORE INTO pending_file_deletions VALUES(OLD.original_path,'audio',OLD.lecture_id);
END;
