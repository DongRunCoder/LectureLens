CREATE TABLE pending_file_deletions (
  file_path TEXT PRIMARY KEY,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL
);

CREATE INDEX idx_pending_file_deletions_scope ON pending_file_deletions(scope_kind, scope_id);
CREATE INDEX idx_documents_file_path ON documents(file_path);
CREATE INDEX idx_audio_chunks_file_path ON audio_chunks(file_path);
CREATE INDEX idx_snapshots_image_path ON snapshots(image_path);

CREATE TRIGGER document_file_deletion AFTER DELETE ON documents WHEN OLD.file_path != '' BEGIN
  INSERT OR IGNORE INTO pending_file_deletions VALUES (OLD.file_path, 'document', OLD.id);
END;

CREATE TRIGGER audio_file_deletion AFTER DELETE ON audio_chunks WHEN OLD.file_path != '' BEGIN
  INSERT OR IGNORE INTO pending_file_deletions VALUES (OLD.file_path, 'audio', OLD.lecture_id);
END;

CREATE TRIGGER snapshot_file_deletion AFTER DELETE ON snapshots WHEN OLD.image_path != '' BEGIN
  INSERT OR IGNORE INTO pending_file_deletions VALUES (OLD.image_path, 'snapshot', OLD.lecture_id);
END;

CREATE TRIGGER document_state_remove BEFORE DELETE ON documents BEGIN
  DELETE FROM jobs WHERE job_type = 'ppt_repair' AND substr(target_id, instr(target_id, ':') + 1) = OLD.id;
  DELETE FROM exam_analyses WHERE course_id = OLD.course_id;
  DELETE FROM concept_nodes WHERE course_id = OLD.course_id;
  DELETE FROM cross_course_clusters WHERE id IN (SELECT cluster_id FROM cross_course_members WHERE course_id = OLD.course_id);
END;

CREATE TRIGGER lecture_state_remove BEFORE DELETE ON lectures BEGIN
  DELETE FROM jobs WHERE job_type = 'ppt_repair' AND (target_id = OLD.id OR substr(target_id, 1, instr(target_id, ':') - 1) = OLD.id);
  DELETE FROM tutor_sessions WHERE lecture_id = OLD.id AND course_id = OLD.course_id;
  DELETE FROM concept_nodes WHERE course_id = OLD.course_id;
  DELETE FROM cross_course_clusters WHERE id IN (SELECT cluster_id FROM cross_course_members WHERE course_id = OLD.course_id);
  UPDATE api_usage_logs SET lecture_id = '' WHERE lecture_id = OLD.id;
END;

CREATE TRIGGER course_state_remove BEFORE DELETE ON courses BEGIN
  DELETE FROM user_memory_items WHERE course_id = OLD.id;
  DELETE FROM agent_runs WHERE course_id = OLD.id;
  DELETE FROM cross_course_clusters WHERE id IN (SELECT cluster_id FROM cross_course_members WHERE course_id = OLD.id);
  UPDATE api_usage_logs SET course_id = '', lecture_id = '' WHERE course_id = OLD.id;
END;

CREATE TRIGGER transcript_fts_remove AFTER DELETE ON transcript_segments BEGIN
  DELETE FROM transcript_fts WHERE segment_id = OLD.id;
END;

CREATE TRIGGER document_pages_fts_remove AFTER DELETE ON document_pages BEGIN
  DELETE FROM document_pages_fts WHERE page_id = OLD.id;
END;

DELETE FROM transcript_fts WHERE NOT EXISTS (
  SELECT 1 FROM transcript_segments WHERE id = transcript_fts.segment_id
);

DELETE FROM document_pages_fts WHERE NOT EXISTS (
  SELECT 1 FROM document_pages WHERE id = document_pages_fts.page_id
);
