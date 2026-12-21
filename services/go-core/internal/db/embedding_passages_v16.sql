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
