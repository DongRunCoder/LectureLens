-- Restrict transcript-window invalidation to one lecture before scanning
-- its segment IDs. Slide and snapshot invalidation use the existing PK.
CREATE INDEX IF NOT EXISTS idx_embeddings_lecture
 ON knowledge_embeddings(lecture_id) WHERE source_type='transcript';
