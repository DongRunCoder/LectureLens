package backup

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
)

func putFile(t *testing.T, root, name, value string) string {
	t.Helper()
	target := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
	return target
}

func assertFile(t *testing.T, root, name, expected string) {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil || string(contents) != expected {
		t.Fatalf("file %s: contents=%q err=%v", name, contents, err)
	}
}

func TestBackupRestoreAcrossDataDirectories(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	source := filepath.Join(root, "原资料")
	target := filepath.Join(root, "恢复资料")
	archive := filepath.Join(root, "学习备份.zip")
	mediaPath := putFile(t, source, "media/l1/raw.wav", "audio contents")
	putFile(t, source, "media/l1/legacy.wav", "legacy audio contents")
	docPath := putFile(t, source, "docs/c1/lecture.pdf", "slide contents")
	imagePath := putFile(t, source, "snapshots/l1/board.png", "image contents")
	queuedPath := putFile(t, source, "media/l1/removed.wav", "pending deletion")
	putFile(t, source, "recording-pending/current.json", "staged recording")
	putFile(t, source, "skills/custom.md", "custom skill")
	putFile(t, source, "secrets.enc", "source key")
	putFile(t, source, "models/whisper.bin", "download")
	putFile(t, source, "cache/preview.png", "temporary")
	putFile(t, target, "models/asr/model.bin", "local model")
	putFile(t, target, "secrets.enc", "target key")
	putFile(t, target, "media/previous/old.wav", "current work")
	store, err := db.Open(filepath.Join(source, databaseName))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	insert := func(statement string, args ...any) {
		t.Helper()
		if _, err := store.DB().Exec(statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	insert(`INSERT INTO courses (id, code, title, created_at, updated_at) VALUES ('c1','MATH','Matrix algebra','now','now')`)
	insert(`INSERT INTO lectures (id,course_id,title,source_type,status,created_at,updated_at) VALUES ('l1','c1','Row rank','live','recorded','now','now')`)
	insert(`INSERT INTO audio_chunks (id,lecture_id,seq_index,start_ms,end_ms,file_path,created_at) VALUES ('a1','l1',0,0,1000,?,'now')`, mediaPath)
	insert(`INSERT INTO audio_chunks (id,lecture_id,seq_index,start_ms,end_ms,file_path,created_at) VALUES ('a2','l1',1,1000,2000,'previous/data/media/l1/legacy.wav','now')`)
	insert(`INSERT INTO documents (id,course_id,lecture_id,doc_type,title,file_path,sha256,created_at) VALUES ('d1','c1','l1','slides','Slides',?,'sha','now')`, docPath)
	insert(`INSERT INTO documents (id,course_id,doc_type,title,file_path,sha256,created_at) VALUES ('d2','c1','homework','Canvas','https://example.test/a','canvas','now')`)
	insert(`INSERT INTO snapshots (id,lecture_id,timestamp_ms,image_path,created_at) VALUES ('s1','l1',0,?,'now')`, imagePath)
	insert(`INSERT INTO pending_file_deletions (file_path,scope_kind,scope_id) VALUES (?,'audio','l1')`, queuedPath)
	insert(`INSERT INTO pending_file_deletions (file_path,scope_kind,scope_id) VALUES ('previous/data/media/l1/removed.wav','audio','l1')`)
	insert(`INSERT INTO transcript_segments (id,lecture_id,seq_index,start_ms,end_ms,raw_text,created_at) VALUES ('t1','l1',0,0,1000,'local caption','now')`)
	insert(`INSERT INTO transcript_fts (segment_id,lecture_id,raw_text,repaired_text,zh_translation) VALUES ('t1','l1','local caption','','')`)
	// Keep the source DB open here to exercise snapshotting committed data still in WAL.
	created, err := Create(ctx, source, archive)
	canonicalArchive, pathErr := filepath.EvalSymlinks(archive)
	if err != nil || pathErr != nil || created.Path != canonicalArchive || created.MissingFiles != 0 {
		t.Fatalf("Create = %+v, %v", created, err)
	}
	archived, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range archived.File {
		if (f.Name == databaseName || f.Name == "media/l1/raw.wav" || f.Name == "skills/custom.md") && f.Method != zip.Deflate {
			t.Errorf("not deflated %s", f.Name)
		}
		if (f.Name == "snapshots/l1/board.png" || f.Name == "docs/c1/lecture.pdf") && f.Method != zip.Store {
			t.Errorf("recompressed %s", f.Name)
		}
		if f.Name == "models/whisper.bin" || f.Name == "cache/preview.png" || f.Name == "secrets.enc" || f.Name == databaseName+"-wal" {
			t.Fatalf("archive unexpectedly contains %s", f.Name)
		}
	}
	if err := archived.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := Restore(ctx, target, archive)
	if err != nil || restored.PreviousPath == "" || restored.MissingFiles != 0 || !restored.ModelsPreserved || restored.ModelFiles != 1 || restored.ModelBytes != 11 || restored.EstimatedBytes == 0 || created.EstimatedBytes == 0 {
		t.Fatalf("Restore = %+v, %v", restored, err)
	}
	assertFile(t, target, "media/l1/raw.wav", "audio contents")
	assertFile(t, target, "media/l1/legacy.wav", "legacy audio contents")
	assertFile(t, target, "docs/c1/lecture.pdf", "slide contents")
	assertFile(t, target, "snapshots/l1/board.png", "image contents")
	assertFile(t, target, "recording-pending/current.json", "staged recording")
	assertFile(t, target, "skills/custom.md", "custom skill")
	assertFile(t, target, "secrets.enc", "target key")
	assertFile(t, target, "models/asr/model.bin", "local model")
	assertFile(t, restored.PreviousPath, "models/asr/model.bin", "local model")
	if _, err := os.Stat(filepath.Join(target, "models", "whisper.bin")); !os.IsNotExist(err) {
		t.Fatal("external model imported")
	}
	assertFile(t, restored.PreviousPath, "media/previous/old.wav", "current work")
	output, err := db.Open(filepath.Join(target, databaseName))
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	for _, check := range []struct{ query, want string }{
		{`SELECT raw_text FROM transcript_fts WHERE transcript_fts MATCH 'caption'`, "local caption"},
		{`SELECT file_path FROM audio_chunks WHERE id='a1'`, filepath.Join(target, "media", "l1", "raw.wav")},
		{`SELECT file_path FROM audio_chunks WHERE id='a2'`, filepath.Join(target, "media", "l1", "legacy.wav")},
		{`SELECT file_path FROM documents WHERE id='d1'`, filepath.Join(target, "docs", "c1", "lecture.pdf")},
		{`SELECT file_path FROM documents WHERE id='d2'`, "https://example.test/a"},
		{`SELECT image_path FROM snapshots WHERE id='s1'`, filepath.Join(target, "snapshots", "l1", "board.png")},
		{`SELECT file_path FROM pending_file_deletions`, filepath.Join(target, "media", "l1", "removed.wav")},
		{`SELECT CAST(COUNT(*) AS TEXT) FROM pending_file_deletions`, "1"},
	} {
		var got string
		if err := output.DB().QueryRow(check.query).Scan(&got); err != nil || got != check.want {
			t.Fatalf("%s: got %q want %q err=%v", check.query, got, check.want, err)
		}
	}
}

func TestRestoreInvalidDatabaseDoesNotReplaceLiveData(t *testing.T) {
	root := t.TempDir()
	current := filepath.Join(root, "data")
	putFile(t, current, "media/l1/keep.wav", "current recording")
	filename := filepath.Join(root, "damaged.zip")
	f, err := os.Create(filename)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	manifestFile, err := w.Create(manifestName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manifestFile.Write([]byte(`{"version":1,"data_root":"/placeholder"}`)); err != nil {
		t.Fatal(err)
	}
	database, err := w.Create(databaseName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Write([]byte("unreadable SQLite")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(context.Background(), current, filename); err == nil {
		t.Fatal("restore accepted a corrupt database")
	}
	assertFile(t, current, "media/l1/keep.wav", "current recording")
	if _, err := os.Stat(previousPath(current)); !os.IsNotExist(err) {
		t.Fatalf("restore attempted to move current workspace: %v", err)
	}
}

func TestWorkspaceLockAndInterruptedRestore(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	unlock, err := LockForService(data)
	if err != nil {
		t.Fatal(err)
	}
	if duplicate, err := LockDataDir(data, true); err == nil {
		duplicate()
		unlock()
		t.Fatal("maintenance acquired the directory while the service held it")
	}
	unlock()
	putFile(t, previousPath(data), "media/l1/keep.wav", "original recording")
	unlock, err = LockForService(data)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	assertFile(t, data, "media/l1/keep.wav", "original recording")
}

func TestRestoreRetainedWorkspaceRecoversPostUpgradeData(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	data := filepath.Join(root, "data")
	archive := filepath.Join(root, "before-upgrade.zip")
	wal := func(fn func(*db.Store)) {
		t.Helper()
		store, err := db.Open(filepath.Join(data, databaseName))
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		fn(store)
	}
	putFile(t, data, "recording-pending/old.0.json", "draft before upgrade")
	wal(func(store *db.Store) {
		if _, err := store.DB().Exec(`INSERT INTO courses (id, code, title, created_at, updated_at) VALUES ('old','OLD','Original','now','now')`); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := Create(ctx, data, archive); err != nil {
		t.Fatal(err)
	}
	newDoc := putFile(t, data, "docs/new/after.pdf", "document written after upgrade")
	putFile(t, data, "recording-pending/new.0.json", "draft after upgrade")
	wal(func(store *db.Store) {
		if _, err := store.DB().Exec(`INSERT INTO courses (id, code, title, created_at, updated_at) VALUES ('new','NEW','Added after upgrade','now','now')`); err != nil {
			t.Fatal(err)
		}
		if _, err := store.DB().Exec(`INSERT INTO documents (id,course_id,doc_type,title,file_path,sha256,created_at) VALUES ('d2','new','slides','Added after upgrade',?,'sha','now')`, newDoc); err != nil {
			t.Fatal(err)
		}
	})
	report, err := Restore(ctx, data, archive)
	if err != nil || report.PreviousPath == "" {
		t.Fatalf("roll back to initial snapshot: %+v %v", report, err)
	}
	putFile(t, data, "secrets.enc", "current machine credentials")
	forward, err := Restore(ctx, data, report.PreviousPath)
	if err != nil || forward.Path != report.PreviousPath || forward.PreviousPath == "" || forward.MissingFiles != 0 {
		t.Fatalf("restore post-upgrade workspace: %+v %v", forward, err)
	}
	assertFile(t, report.PreviousPath, "recording-pending/new.0.json", "draft after upgrade")
	assertFile(t, data, "recording-pending/new.0.json", "draft after upgrade")
	assertFile(t, data, "docs/new/after.pdf", "document written after upgrade")
	assertFile(t, data, "secrets.enc", "current machine credentials")
	wal(func(store *db.Store) {
		var got string
		if err := store.DB().QueryRow(`SELECT file_path FROM documents WHERE id='d2'`).Scan(&got); err != nil || got != newDoc {
			t.Fatalf("restored reference: got %q want %q, %v", got, newDoc, err)
		}
	})
}

func TestUpgradeSnapshotPreservesWorkspaceInterruptedBeforeFirstMigration(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	data := filepath.Join(root, "data")
	putFile(t, data, "recording-pending/l1.0.json", "partial recording")
	input, err := sql.Open("sqlite", filepath.Join(data, databaseName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := input.Exec(`CREATE TABLE before_first_run (value TEXT); INSERT INTO before_first_run VALUES ('keep me')`); err != nil {
		t.Fatal(err)
	}
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateUpgradeSnapshot(ctx, data, 1); err == nil {
		t.Fatal("upgrade backup accepted an unexpected schema version")
	}
	snapshot, err := CreateUpgradeSnapshot(ctx, data, 0)
	if err != nil || snapshot.Path == "" || snapshot.SchemaVersion != 0 {
		t.Fatalf("snapshot of schema v0: %+v %v", snapshot, err)
	}
	if version, err := db.InspectSchema(ctx, filepath.Join(data, databaseName)); err != nil || version != 0 {
		t.Fatalf("snapshot changed source schema: %d %v", version, err)
	}
	destination := filepath.Join(root, "restored")
	if _, err := Restore(ctx, destination, snapshot.Path); err != nil {
		t.Fatal(err)
	}
	assertFile(t, destination, "recording-pending/l1.0.json", "partial recording")
	output, err := db.Open(filepath.Join(destination, databaseName))
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	var got string
	if err := output.DB().QueryRow(`SELECT value FROM before_first_run`).Scan(&got); err != nil || got != "keep me" {
		t.Fatalf("restored original data %q: %v", got, err)
	}
}

func TestRestoreJournalRecovery(t *testing.T) {
	for _, tt := range []struct {
		name                   string
		live, previous, stage  string
		wantLive, wantPrevious string
	}{
		{name: "prepared", live: "original", stage: "replacement", wantLive: "original"},
		{name: "old moved", previous: "original", stage: "replacement", wantLive: "original"},
		{name: "replacement published", live: "replacement", previous: "original", wantLive: "replacement", wantPrevious: "original"},
		{name: "new profile interrupted", stage: "replacement"},
		{name: "new profile published", live: "replacement", wantLive: "replacement"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			data := filepath.Join(root, "data")
			stage := filepath.Join(root, ".lecture-lens-restore-fixture")
			previous := data + ".before-restore-fixture"
			for dir, body := range map[string]string{data: tt.live, stage: tt.stage, previous: tt.previous} {
				if body != "" {
					putFile(t, dir, "models/asr.bin", "local")
					putFile(t, dir, "recording-pending/l1.0.json", body)
				}
			}
			journal, err := json.Marshal(map[string]any{"version": 1, "stage": filepath.Base(stage), "previous": filepath.Base(previous)})
			if err != nil {
				t.Fatal(err)
			}
			putFile(t, root, "data.restore-journal", string(journal))
			for i := 0; i < 2; i++ {
				unlock, err := LockForService(data)
				if err != nil {
					t.Fatalf("recover attempt %d: %v", i, err)
				}
				unlock()
			}
			for dir, want := range map[string]string{data: tt.wantLive, previous: tt.wantPrevious, stage: "", data + ".restore-journal": ""} {
				if want != "" {
					assertFile(t, dir, "models/asr.bin", "local")
					assertFile(t, dir, "recording-pending/l1.0.json", want)
				} else if _, err := os.Stat(dir); !os.IsNotExist(err) {
					t.Fatalf("expected %s to be absent: %v", dir, err)
				}
			}
		})
	}
}
