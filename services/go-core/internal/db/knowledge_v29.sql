-- Widen the source constraint without abandoning a published index.
-- Both copies and the FTS backfill share the migration transaction.
CREATE TABLE previous_passages AS SELECT * FROM knowledge_embedding_passages;
CREATE TABLE previous_embeddings AS SELECT * FROM knowledge_embeddings;
DROP TABLE knowledge_embedding_passages;
DROP TABLE knowledge_embeddings;
CREATE TABLE knowledge_embeddings (
  course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
  source_type TEXT NOT NULL CHECK(source_type IN ('slide', 'transcript', 'snapshot')),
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

CREATE TABLE IF NOT EXISTS knowledge_embedding_passages (
  source_type TEXT NOT NULL,
  source_id TEXT NOT NULL,
  embedding_space TEXT NOT NULL,
  passage_index INTEGER NOT NULL CHECK (passage_index > 0),
  content_text TEXT NOT NULL,
  vector_blob BLOB NOT NULL,
  PRIMARY KEY (source_type, source_id, embedding_space, passage_index),
  FOREIGN KEY (source_type, source_id, embedding_space)
    REFERENCES knowledge_embeddings (source_type, source_id, embedding_space) ON DELETE CASCADE
) WITHOUT ROWID;

ALTER TABLE knowledge_embeddings ADD COLUMN section_title TEXT NOT NULL DEFAULT '';
ALTER TABLE knowledge_embeddings ADD COLUMN start_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE knowledge_embeddings ADD COLUMN end_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE knowledge_embeddings ADD COLUMN segment_ids TEXT NOT NULL DEFAULT '[]';
ALTER TABLE knowledge_embedding_passages ADD COLUMN section_title TEXT NOT NULL DEFAULT '';
ALTER TABLE knowledge_embedding_passages ADD COLUMN start_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE knowledge_embedding_passages ADD COLUMN end_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE knowledge_embedding_passages ADD COLUMN segment_ids TEXT NOT NULL DEFAULT '[]';
ALTER TABLE knowledge_embedding_passages ADD COLUMN page_no INTEGER NOT NULL DEFAULT 0;
INSERT INTO knowledge_embeddings SELECT * FROM previous_embeddings;
INSERT INTO knowledge_embedding_passages SELECT * FROM previous_passages;
DROP TABLE previous_passages;
DROP TABLE previous_embeddings;

-- Same content policy as DocumentPage.StudyText. Keep a partial import
-- searchable when the representative page is outside the imported range.
CREATE VIEW IF NOT EXISTS searchable_pages AS
SELECT p.id, p.page_no, p.document_id,
 CASE WHEN trim(p.enhanced_markdown)='' THEN coalesce(nullif(trim(p.clean_text),''),trim(p.raw_text))
      WHEN instr(trim(p.enhanced_markdown),trim(p.clean_text))>0 THEN trim(p.enhanced_markdown)
      ELSE trim(p.enhanced_markdown)||char(10)||char(10)||trim(p.clean_text) END AS study_text
FROM document_pages p
WHERE p.is_overlay_frame=0 OR NOT EXISTS (
 SELECT 1 FROM document_pages rep WHERE rep.document_id=p.document_id
 AND rep.page_no=p.representative_page_no AND rep.id<>p.id
 AND trim(rep.raw_text||rep.clean_text||rep.enhanced_markdown)<>''
);
CREATE TRIGGER IF NOT EXISTS page_selection_changed AFTER UPDATE OF clean_text,is_overlay_frame,representative_page_no ON document_pages
WHEN NEW.clean_text<>OLD.clean_text OR NEW.is_overlay_frame<>OLD.is_overlay_frame OR NEW.representative_page_no<>OLD.representative_page_no
BEGIN
 DELETE FROM knowledge_embeddings WHERE source_type='slide' AND source_id=OLD.id;
 UPDATE documents SET index_revision=index_revision+1 WHERE id=NEW.document_id;
 DELETE FROM course_embedding_runs WHERE course_id=(SELECT course_id FROM documents WHERE id=NEW.document_id);
END;
UPDATE documents SET index_revision=index_revision+1 WHERE id IN (
 SELECT document_id FROM document_pages WHERE clean_text<>'' OR enhanced_markdown<>'' OR is_overlay_frame=1
);

CREATE VIRTUAL TABLE IF NOT EXISTS snapshot_fts USING fts5(snapshot_id UNINDEXED, ocr_markdown);
DELETE FROM snapshot_fts;
INSERT INTO snapshot_fts SELECT id,ocr_markdown FROM snapshots WHERE trim(ocr_markdown)<>'';
UPDATE lectures SET index_revision=index_revision+1 WHERE id IN (
 SELECT lecture_id FROM snapshots WHERE trim(ocr_markdown)<>''
);
CREATE TRIGGER IF NOT EXISTS snapshot_index_insert AFTER INSERT ON snapshots WHEN trim(NEW.ocr_markdown)<>''
BEGIN
 INSERT INTO snapshot_fts VALUES(NEW.id,NEW.ocr_markdown);
 UPDATE lectures SET index_revision=index_revision+1 WHERE id=NEW.lecture_id;
 DELETE FROM course_embedding_runs WHERE course_id=(SELECT course_id FROM lectures WHERE id=NEW.lecture_id);
END;
CREATE TRIGGER IF NOT EXISTS snapshot_index_update AFTER UPDATE OF ocr_markdown,timestamp_ms,lecture_id ON snapshots
WHEN NEW.ocr_markdown<>OLD.ocr_markdown OR NEW.timestamp_ms<>OLD.timestamp_ms OR NEW.lecture_id<>OLD.lecture_id
BEGIN
 DELETE FROM snapshot_fts WHERE snapshot_id=OLD.id;
 INSERT INTO snapshot_fts SELECT NEW.id,NEW.ocr_markdown WHERE trim(NEW.ocr_markdown)<>'';
 DELETE FROM knowledge_embeddings WHERE source_type='snapshot' AND source_id=OLD.id;
 UPDATE lectures SET index_revision=index_revision+1 WHERE id IN (OLD.lecture_id,NEW.lecture_id);
 DELETE FROM course_embedding_runs WHERE course_id IN (SELECT course_id FROM lectures WHERE id IN (OLD.lecture_id,NEW.lecture_id));
END;
CREATE TRIGGER IF NOT EXISTS snapshot_index_delete AFTER DELETE ON snapshots
BEGIN
 DELETE FROM snapshot_fts WHERE snapshot_id=OLD.id;
 DELETE FROM knowledge_embeddings WHERE source_type='snapshot' AND source_id=OLD.id;
 UPDATE lectures SET index_revision=index_revision+1 WHERE id=OLD.lecture_id;
 DELETE FROM course_embedding_runs WHERE course_id=(SELECT course_id FROM lectures WHERE id=OLD.lecture_id);
END;
