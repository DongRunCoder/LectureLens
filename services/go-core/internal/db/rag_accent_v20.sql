-- Dirty generations are persisted with the same transaction as their source.
ALTER TABLE documents ADD COLUMN index_revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE documents ADD COLUMN indexed_revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE documents ADD COLUMN indexed_space TEXT NOT NULL DEFAULT '';
ALTER TABLE lectures ADD COLUMN index_revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE lectures ADD COLUMN indexed_revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE lectures ADD COLUMN indexed_space TEXT NOT NULL DEFAULT '';
ALTER TABLE knowledge_embeddings ADD COLUMN section_title TEXT NOT NULL DEFAULT '';
ALTER TABLE knowledge_embeddings ADD COLUMN start_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE knowledge_embeddings ADD COLUMN end_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE knowledge_embeddings ADD COLUMN segment_ids TEXT NOT NULL DEFAULT '[]';
ALTER TABLE knowledge_embedding_passages ADD COLUMN section_title TEXT NOT NULL DEFAULT '';
ALTER TABLE knowledge_embedding_passages ADD COLUMN start_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE knowledge_embedding_passages ADD COLUMN end_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE knowledge_embedding_passages ADD COLUMN segment_ids TEXT NOT NULL DEFAULT '[]';
ALTER TABLE knowledge_embedding_passages ADD COLUMN page_no INTEGER NOT NULL DEFAULT 0;
CREATE TABLE lecture_asr_preferences (
 lecture_id TEXT NOT NULL REFERENCES lectures(id) ON DELETE CASCADE,
 start_ms INTEGER NOT NULL, local_only INTEGER NOT NULL,
 PRIMARY KEY(lecture_id,start_ms)
);
CREATE TABLE accent_corrections (
 id TEXT PRIMARY KEY, course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
 original TEXT NOT NULL COLLATE NOCASE, correction TEXT NOT NULL COLLATE NOCASE,
 frequency INTEGER NOT NULL DEFAULT 0, context TEXT NOT NULL DEFAULT '',
 confidence REAL NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'pending',
 revision INTEGER NOT NULL DEFAULT 1, updated_at TEXT NOT NULL,
 UNIQUE(course_id,original,correction)
);
CREATE TABLE accent_examples (
 segment_id TEXT PRIMARY KEY REFERENCES transcript_segments(id) ON DELETE CASCADE,
 correction_id TEXT NOT NULL REFERENCES accent_corrections(id) ON DELETE CASCADE
);
CREATE INDEX accent_by_rule ON accent_examples(correction_id);
CREATE TABLE accent_history (
 correction_id TEXT NOT NULL REFERENCES accent_corrections(id) ON DELETE CASCADE,
 revision INTEGER NOT NULL, status TEXT NOT NULL, changed_at TEXT NOT NULL,
 PRIMARY KEY(correction_id,revision)
);
CREATE TRIGGER accent_revision AFTER UPDATE OF revision ON accent_corrections BEGIN
 INSERT OR IGNORE INTO accent_history VALUES(OLD.id,OLD.revision,OLD.status,OLD.updated_at);
 INSERT INTO accent_history VALUES(NEW.id,NEW.revision,NEW.status,NEW.updated_at);
END;
CREATE TRIGGER accent_revoke AFTER UPDATE OF is_user_verified ON transcript_segments
WHEN NEW.is_user_verified=0 AND OLD.is_user_verified=1 BEGIN
 DELETE FROM accent_examples WHERE segment_id=NEW.id;
END;
CREATE TRIGGER accent_insert AFTER INSERT ON accent_examples BEGIN
 UPDATE accent_corrections SET frequency=frequency+1,revision=revision+1,
 confidence=min(1.0,(frequency+1)/2.0),
 status=CASE WHEN status IN ('disabled','confirmed') THEN status WHEN frequency+1>=2 THEN 'active' ELSE 'pending' END,
 updated_at=datetime('now') WHERE id=NEW.correction_id;
END;
CREATE TRIGGER accent_delete AFTER DELETE ON accent_examples BEGIN
 UPDATE accent_corrections SET frequency=frequency-1,revision=revision+1,
 confidence=min(1.0,(frequency-1)/2.0),
 status=CASE WHEN status IN ('disabled','confirmed') THEN status WHEN frequency-1>=2 THEN 'active' ELSE 'pending' END,
 updated_at=datetime('now') WHERE id=OLD.correction_id;
END;
CREATE TRIGGER dirty_document_insert AFTER INSERT ON document_pages
BEGIN
  UPDATE documents SET index_revision=index_revision+1 WHERE id=NEW.document_id;
END;
CREATE TRIGGER dirty_document_update AFTER UPDATE OF raw_text,enhanced_markdown,page_no,document_id ON document_pages
WHEN OLD.raw_text IS NOT NEW.raw_text
  OR OLD.enhanced_markdown IS NOT NEW.enhanced_markdown
  OR OLD.page_no IS NOT NEW.page_no
  OR OLD.document_id IS NOT NEW.document_id
BEGIN
  UPDATE documents SET index_revision=index_revision+1 WHERE id=NEW.document_id;
END;
CREATE TRIGGER dirty_document_delete AFTER DELETE ON document_pages
BEGIN
  UPDATE documents SET index_revision=index_revision+1 WHERE id=OLD.document_id;
END;
CREATE TRIGGER dirty_lecture_insert AFTER INSERT ON transcript_segments
BEGIN
  UPDATE lectures SET index_revision=index_revision+1 WHERE id=NEW.lecture_id;
END;
CREATE TRIGGER dirty_lecture_update AFTER UPDATE OF raw_text,repaired_text,zh_translation,repair_zh_translation,repair_confidence,is_user_verified,start_ms,end_ms,slide_page_id,lecture_id ON transcript_segments
WHEN OLD.raw_text IS NOT NEW.raw_text
  OR OLD.repaired_text IS NOT NEW.repaired_text
  OR OLD.zh_translation IS NOT NEW.zh_translation
  OR OLD.repair_zh_translation IS NOT NEW.repair_zh_translation
  OR OLD.repair_confidence IS NOT NEW.repair_confidence
  OR OLD.is_user_verified IS NOT NEW.is_user_verified
  OR OLD.start_ms IS NOT NEW.start_ms
  OR OLD.end_ms IS NOT NEW.end_ms
  OR OLD.slide_page_id IS NOT NEW.slide_page_id
  OR OLD.lecture_id IS NOT NEW.lecture_id
BEGIN
  UPDATE lectures SET index_revision=index_revision+1 WHERE id=NEW.lecture_id;
  DELETE FROM knowledge_embeddings WHERE source_type='transcript' AND lecture_id=OLD.lecture_id
    AND EXISTS (SELECT 1 FROM json_each(segment_ids) WHERE value=OLD.id);
END;
CREATE TRIGGER dirty_lecture_delete AFTER DELETE ON transcript_segments
BEGIN
  UPDATE lectures SET index_revision=index_revision+1 WHERE id=OLD.lecture_id;
  DELETE FROM knowledge_embeddings WHERE source_type='transcript' AND lecture_id=OLD.lecture_id
    AND EXISTS (SELECT 1 FROM json_each(segment_ids) WHERE value=OLD.id);
END;
CREATE TRIGGER lecture_index_ready AFTER UPDATE OF status ON lectures
WHEN OLD.status IS NOT NEW.status AND NEW.status IN ('recorded','repaired','recovered','imported')
BEGIN
 UPDATE lectures SET index_revision=index_revision+1 WHERE id=NEW.id;
END;
