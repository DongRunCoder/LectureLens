ALTER TABLE transcript_segments ADD COLUMN repair_revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE transcript_segments ADD COLUMN repair_zh_translation TEXT NOT NULL DEFAULT '';

-- Earlier builds could retain an approval after replacing its text. Those flags
-- cannot be attributed to a particular candidate. Preserve the candidate, but
-- require new approval. A legacy translation attached to a candidate travels with it.
UPDATE transcript_segments
SET is_user_verified = 0,
    repair_revision = CASE WHEN repaired_text != '' THEN 1 ELSE 0 END,
    repair_zh_translation = CASE WHEN repaired_text != '' THEN zh_translation ELSE '' END,
    zh_translation = CASE WHEN repaired_text != '' THEN '' ELSE zh_translation END
WHERE is_user_verified != 0 OR repaired_text != '';

-- Keep the Diff Guard threshold aligned with repo.MinSafeRepairConfidence.
CREATE VIEW transcript_knowledge AS
SELECT id, lecture_id, start_ms, raw_text,
       CASE WHEN repaired_text != '' AND (repair_confidence >= 0.7 OR is_user_verified = 1)
            THEN repaired_text ELSE '' END AS repaired_text,
       CASE WHEN repaired_text != '' AND (repair_confidence >= 0.7 OR is_user_verified = 1)
            THEN COALESCE(NULLIF(repair_zh_translation, ''), zh_translation) ELSE zh_translation END AS zh_translation
FROM transcript_segments;

UPDATE transcript_fts
SET (repaired_text, zh_translation) = (
  SELECT k.repaired_text, k.zh_translation FROM transcript_knowledge k WHERE k.id = transcript_fts.segment_id
)
WHERE segment_id IN (SELECT id FROM transcript_segments WHERE repaired_text != '');

DELETE FROM knowledge_embeddings WHERE source_type = 'transcript' AND source_id IN (
  SELECT id FROM transcript_segments WHERE repaired_text != '' AND repair_confidence < 0.7
);

DROP TRIGGER embedding_segment_change;

CREATE TRIGGER transcript_knowledge_change
AFTER UPDATE OF raw_text, repaired_text, zh_translation, repair_zh_translation, repair_confidence, is_user_verified, start_ms, lecture_id ON transcript_segments
WHEN OLD.raw_text IS NOT NEW.raw_text OR OLD.repaired_text IS NOT NEW.repaired_text
  OR OLD.zh_translation IS NOT NEW.zh_translation OR OLD.repair_zh_translation IS NOT NEW.repair_zh_translation
  OR OLD.repair_confidence IS NOT NEW.repair_confidence OR OLD.is_user_verified IS NOT NEW.is_user_verified
  OR OLD.start_ms IS NOT NEW.start_ms OR OLD.lecture_id IS NOT NEW.lecture_id
BEGIN
  UPDATE transcript_fts
  SET raw_text = NEW.raw_text, lecture_id = NEW.lecture_id,
      (repaired_text, zh_translation) = (SELECT repaired_text, zh_translation FROM transcript_knowledge WHERE id = NEW.id)
  WHERE segment_id = NEW.id;
  DELETE FROM knowledge_embeddings WHERE source_type = 'transcript' AND source_id = NEW.id;
END;
