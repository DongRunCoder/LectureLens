CREATE TABLE IF NOT EXISTS lecture_captures(
 capture_id TEXT PRIMARY KEY,
 lecture_id TEXT NOT NULL REFERENCES lectures(id) ON DELETE CASCADE,
 start_ms INTEGER NOT NULL,through_ms INTEGER NOT NULL DEFAULT 0,
 state TEXT NOT NULL,local_only INTEGER NOT NULL,created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS lecture_capture_ranges ON lecture_captures(lecture_id,start_ms);
CREATE UNIQUE INDEX IF NOT EXISTS single_recording ON lecture_captures((1)) WHERE state IN ('active','paused');
CREATE TABLE IF NOT EXISTS transcript_imports(
 id TEXT PRIMARY KEY,lecture_id TEXT NOT NULL REFERENCES lectures(id) ON DELETE CASCADE,
 request_id TEXT NOT NULL,sha256 TEXT NOT NULL,mode TEXT NOT NULL,job_id TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL, UNIQUE(lecture_id,request_id)
);
CREATE INDEX IF NOT EXISTS subtitle_import_segments ON transcript_segments(import_id,seq_index) WHERE import_id<>'';
CREATE TABLE IF NOT EXISTS media_imports(
 id TEXT PRIMARY KEY,lecture_id TEXT NOT NULL REFERENCES lectures(id) ON DELETE CASCADE,
 request_id TEXT NOT NULL,original_path TEXT NOT NULL,sha256 TEXT NOT NULL,
 start_ms INTEGER NOT NULL DEFAULT 0, sample_rate INTEGER, sample_count INTEGER,
 job_id TEXT NOT NULL DEFAULT '',created_at TEXT NOT NULL, UNIQUE(lecture_id,request_id)
);
CREATE TABLE IF NOT EXISTS media_slices(
 import_id TEXT NOT NULL REFERENCES media_imports(id) ON DELETE CASCADE,
 seq_index INTEGER NOT NULL, start_sample INTEGER NOT NULL,end_sample INTEGER NOT NULL,
 chunk_id TEXT NOT NULL REFERENCES audio_chunks(id) ON DELETE CASCADE,
 PRIMARY KEY(import_id,seq_index),UNIQUE(chunk_id)
);

CREATE TRIGGER IF NOT EXISTS media_original_deletion AFTER DELETE ON media_imports BEGIN
 INSERT OR IGNORE INTO pending_file_deletions VALUES(OLD.original_path,'audio',OLD.lecture_id);
END;
