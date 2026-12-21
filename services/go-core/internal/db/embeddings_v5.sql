-- v4 caches named only the requested model. Endpoint provenance cannot be recovered.
DROP TABLE IF EXISTS knowledge_embeddings;

CREATE TABLE knowledge_embeddings (
  course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
  source_type TEXT NOT NULL CHECK(source_type IN ('slide', 'transcript')),
  source_id TEXT NOT NULL,
  embedding_space TEXT NOT NULL,
  citation TEXT NOT NULL,
  title TEXT NOT NULL DEFAULT '',
  content_text TEXT NOT NULL,
  content_sha256 TEXT NOT NULL,
  model TEXT NOT NULL,
  dimensions INTEGER NOT NULL CHECK(dimensions > 0),
  vector_blob BLOB NOT NULL CHECK(length(vector_blob) = dimensions * 4),
  page_no INTEGER NOT NULL DEFAULT 0,
  lecture_id TEXT NOT NULL DEFAULT '',
  timestamp_ms INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  PRIMARY KEY(source_type, source_id, embedding_space)
);

CREATE INDEX idx_embeddings_course ON knowledge_embeddings(course_id, embedding_space, dimensions);

CREATE TRIGGER embedding_document_delete BEFORE DELETE ON documents BEGIN
  DELETE FROM knowledge_embeddings WHERE source_type = 'slide' AND source_id IN (
    SELECT id FROM document_pages WHERE document_id = OLD.id
  );
END;

CREATE TRIGGER embedding_lecture_delete BEFORE DELETE ON lectures BEGIN
  DELETE FROM knowledge_embeddings WHERE source_type = 'transcript' AND source_id IN (
    SELECT id FROM transcript_segments WHERE lecture_id = OLD.id
  );
END;

CREATE TRIGGER embedding_course_delete AFTER DELETE ON courses BEGIN
  DELETE FROM knowledge_embeddings WHERE course_id = OLD.id;
END;

CREATE TRIGGER embedding_page_delete AFTER DELETE ON document_pages BEGIN
  DELETE FROM knowledge_embeddings WHERE source_type = 'slide' AND source_id = OLD.id;
END;

CREATE TRIGGER embedding_segment_delete AFTER DELETE ON transcript_segments BEGIN
  DELETE FROM knowledge_embeddings WHERE source_type = 'transcript' AND source_id = OLD.id;
END;

CREATE TRIGGER embedding_page_change
AFTER UPDATE OF raw_text, enhanced_markdown, page_no, document_id ON document_pages
WHEN OLD.raw_text IS NOT NEW.raw_text OR OLD.enhanced_markdown IS NOT NEW.enhanced_markdown
  OR OLD.page_no IS NOT NEW.page_no OR OLD.document_id IS NOT NEW.document_id
BEGIN
  DELETE FROM knowledge_embeddings WHERE source_type = 'slide' AND source_id = OLD.id;
END;

CREATE TRIGGER embedding_segment_change
AFTER UPDATE OF raw_text, repaired_text, zh_translation, start_ms, lecture_id ON transcript_segments
WHEN OLD.raw_text IS NOT NEW.raw_text OR OLD.repaired_text IS NOT NEW.repaired_text
  OR OLD.zh_translation IS NOT NEW.zh_translation OR OLD.start_ms IS NOT NEW.start_ms
  OR OLD.lecture_id IS NOT NEW.lecture_id
BEGIN
  DELETE FROM knowledge_embeddings WHERE source_type = 'transcript' AND source_id = OLD.id;
END;
