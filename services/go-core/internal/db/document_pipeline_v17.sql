CREATE UNIQUE INDEX IF NOT EXISTS idx_document_ocr_job_target ON jobs(target_id) WHERE job_type = 'document_ocr';

CREATE TRIGGER IF NOT EXISTS document_ocr_job_remove AFTER DELETE ON documents BEGIN
  DELETE FROM jobs WHERE job_type = 'document_ocr' AND target_id = OLD.id;
END;
