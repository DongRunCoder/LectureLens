package models

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Explicit opt-in only. Normal tests never fetch weights or use a user's profile.
func TestOptInWhisper(t *testing.T) {
	python := os.Getenv("LECTURE_LENS_TEST_WHISPER")
	if python == "" {
		t.Skip("needs an isolated Python runtime and network")
	}
	data := t.TempDir()
	m, err := New(data, http.DefaultTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	events, stop := m.Subscribe()
	defer stop()
	const id = "whisper-small.en-int8"
	if err := m.Start(id); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(10 * time.Minute)
	for {
		select {
		case <-deadline:
			t.Fatal("timeout")
		case p := <-events:
			if p.State == "failed" {
				_, mirrors := m.Catalog()
				t.Fatal(p, mirrors)
			}
			if p.Installed {
				t.Log(p)
				cmd := exec.Command(python, "-B", "-c", `import sys,os,base64
from app.asr import WhisperEngine
engine=WhisperEngine()
assert engine.transcribe_pcm(base64.b64encode(bytes(48000)), "en", "")==[]
print("Whisper",engine._ensure_model().model.device,"loaded")`)
				cmd.Dir = filepath.Join("..", "..", "..", "py-worker")
				cmd.Env = append(os.Environ(), "LECTURE_LENS_DATA_DIR="+data, "HF_HUB_OFFLINE=1", "LECTURE_LENS_WHISPER_MODEL=")
				result, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatal(err, string(result))
				}
				t.Log(string(result))
				if err := m.Delete(id); err != nil {
					t.Fatal(err)
				}
				list, _ := m.Catalog()
				if list[0].Installed {
					t.Fatal("failed to uninstall")
				}
				return
			}
		}
	}
}
