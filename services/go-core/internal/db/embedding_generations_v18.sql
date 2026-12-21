-- Search reads only published rows. In-flight provider batches survive a crash
-- independently of the last complete index.
CREATE TABLE IF NOT EXISTS course_embedding_publications (
  course_id TEXT PRIMARY KEY REFERENCES courses(id) ON DELETE CASCADE,
  embedding_space TEXT NOT NULL,
  generation_id TEXT NOT NULL
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS course_embedding_runs (
  course_id TEXT PRIMARY KEY REFERENCES courses(id) ON DELETE CASCADE,
  generation_id TEXT NOT NULL,
  attempt_id TEXT NOT NULL,
  source_snapshot TEXT NOT NULL,
  credential_stamp TEXT NOT NULL,
  refresh INTEGER NOT NULL CHECK(refresh IN (0, 1))
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS course_embedding_batches (
  course_id TEXT NOT NULL REFERENCES course_embedding_runs(course_id) ON DELETE CASCADE,
  embedding_space TEXT NOT NULL,
  batch_index INTEGER NOT NULL CHECK(batch_index >= 0),
  input_stamp TEXT NOT NULL,
  item_count INTEGER NOT NULL CHECK(item_count > 0),
  dimensions INTEGER NOT NULL CHECK(dimensions > 0),
  vectors BLOB NOT NULL CHECK(length(vectors) = dimensions * item_count * 4),
  PRIMARY KEY(course_id, embedding_space, batch_index)
) WITHOUT ROWID;

CREATE TRIGGER IF NOT EXISTS embedding_run_document_removed AFTER DELETE ON documents BEGIN
  DELETE FROM course_embedding_runs WHERE course_id = OLD.course_id;
END;

CREATE TRIGGER IF NOT EXISTS embedding_run_page_added AFTER INSERT ON document_pages
WHEN trim(NEW.raw_text || NEW.enhanced_markdown) <> ''
BEGIN
  DELETE FROM course_embedding_runs WHERE course_id = (SELECT course_id FROM documents WHERE id = NEW.document_id);
END;

CREATE TRIGGER IF NOT EXISTS embedding_run_page_changed AFTER UPDATE OF raw_text, enhanced_markdown, page_no, document_id ON document_pages
WHEN OLD.raw_text IS NOT NEW.raw_text OR OLD.enhanced_markdown IS NOT NEW.enhanced_markdown
  OR OLD.page_no IS NOT NEW.page_no OR OLD.document_id IS NOT NEW.document_id
BEGIN
  DELETE FROM course_embedding_runs WHERE course_id IN (
    SELECT course_id FROM documents WHERE id IN (OLD.document_id, NEW.document_id)
  );
END;

CREATE TRIGGER IF NOT EXISTS embedding_run_page_removed AFTER DELETE ON document_pages BEGIN
  DELETE FROM course_embedding_runs WHERE course_id = (SELECT course_id FROM documents WHERE id = OLD.document_id);
END;

CREATE TRIGGER IF NOT EXISTS embedding_run_lecture_removed AFTER DELETE ON lectures BEGIN
  DELETE FROM course_embedding_runs WHERE course_id = OLD.course_id;
END;

CREATE TRIGGER IF NOT EXISTS embedding_run_segment_added AFTER INSERT ON transcript_segments BEGIN
  DELETE FROM course_embedding_runs WHERE course_id = (SELECT course_id FROM lectures WHERE id = NEW.lecture_id);
END;

CREATE TRIGGER IF NOT EXISTS embedding_run_segment_changed AFTER UPDATE OF raw_text, repaired_text, zh_translation, repair_zh_translation,
  repair_confidence, is_user_verified, start_ms, lecture_id ON transcript_segments
WHEN OLD.raw_text IS NOT NEW.raw_text OR OLD.repaired_text IS NOT NEW.repaired_text
  OR OLD.zh_translation IS NOT NEW.zh_translation OR OLD.repair_zh_translation IS NOT NEW.repair_zh_translation
  OR OLD.repair_confidence IS NOT NEW.repair_confidence OR OLD.is_user_verified IS NOT NEW.is_user_verified
  OR OLD.start_ms IS NOT NEW.start_ms OR OLD.lecture_id IS NOT NEW.lecture_id
BEGIN
  DELETE FROM course_embedding_runs WHERE course_id IN (
    SELECT course_id FROM lectures WHERE id IN (OLD.lecture_id, NEW.lecture_id)
  );
END;

CREATE TRIGGER IF NOT EXISTS embedding_run_segment_removed AFTER DELETE ON transcript_segments BEGIN
  DELETE FROM course_embedding_runs WHERE course_id = (SELECT course_id FROM lectures WHERE id = OLD.lecture_id);
END;
