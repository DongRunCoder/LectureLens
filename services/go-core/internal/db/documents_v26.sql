CREATE INDEX IF NOT EXISTS documents_active ON documents(course_id,is_active,doc_type);
CREATE TABLE IF NOT EXISTS document_page_tasks (
 document_id TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
 revision INTEGER NOT NULL, page_no INTEGER NOT NULL, generation INTEGER NOT NULL DEFAULT 0,
 state TEXT NOT NULL DEFAULT 'queued', attempts INTEGER NOT NULL DEFAULT 0,
 retry_at_ms INTEGER NOT NULL DEFAULT 0, lease_until_ms INTEGER NOT NULL DEFAULT 0,
 lease_token TEXT NOT NULL DEFAULT '', error_code TEXT NOT NULL DEFAULT '',
 result_revision INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(document_id,revision,page_no,generation)
);
CREATE INDEX IF NOT EXISTS document_page_due ON document_page_tasks(document_id,revision,state,retry_at_ms,page_no);
INSERT OR IGNORE INTO document_page_tasks(document_id,revision,page_no,state,result_revision)
 SELECT p.document_id,d.revision,p.page_no,
 CASE WHEN trim(p.enhanced_markdown)='' THEN 'queued' ELSE 'done' END,
 CASE WHEN trim(p.enhanced_markdown)='' THEN 0 ELSE 1 END
 FROM document_pages p JOIN documents d ON p.document_id=d.id WHERE p.needs_vision=1;
CREATE TRIGGER IF NOT EXISTS document_page_enqueue AFTER INSERT ON document_pages
 WHEN NEW.needs_vision=1 BEGIN
 INSERT OR IGNORE INTO document_page_tasks(document_id,revision,page_no,state,result_revision)
 SELECT NEW.document_id,revision,NEW.page_no,
 CASE WHEN trim(NEW.enhanced_markdown)='' THEN 'queued' ELSE 'done' END,
 CASE WHEN trim(NEW.enhanced_markdown)='' THEN 0 ELSE 1 END
 FROM documents WHERE id=NEW.document_id;
END;
