package db

import (
	"path/filepath"
	"testing"
)

func TestKnowledgeBackfillPreservesPassages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "previous.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.DB().Exec(`INSERT INTO courses(id,code,title,created_at,updated_at) VALUES('c','c','c','','');
 INSERT INTO lectures(id,course_id,title,created_at,updated_at) VALUES('l','c','l','','');
 INSERT INTO snapshots(id,lecture_id,timestamp_ms,image_path,ocr_markdown,created_at) VALUES('b','l',0,'b','legacy','');
 INSERT INTO knowledge_embeddings(course_id,source_type,source_id,embedding_space,citation,content_text,content_sha256,model,dimensions,vector_blob,created_at)
 VALUES('c','slide','p','s','ref','text','hash','m',1,zeroblob(4),'');
 INSERT INTO knowledge_embedding_passages(source_type,source_id,embedding_space,passage_index,content_text,vector_blob)
 VALUES('slide','p','s',1,'passage',zeroblob(4));
 DELETE FROM snapshot_fts;
 DELETE FROM schema_migrations WHERE version>=29;`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err = db.DB().QueryRow(`SELECT count(*) FROM snapshot_fts,knowledge_embeddings e JOIN knowledge_embedding_passages p USING(source_id,source_type,embedding_space) WHERE snapshot_fts MATCH 'legacy' AND e.content_sha256='hash' AND p.content_text='passage'`).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
