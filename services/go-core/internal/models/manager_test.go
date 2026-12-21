package models

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSignedManifestAndRange(t *testing.T) {
	dir := t.TempDir()
	m, err := New(dir, http.DefaultTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	if validManifest(append([]byte("!"), manifest...)) {
		t.Fatal("accepted tampering")
	}
	if m.Start("../escape") == nil || m.Delete("unknown") == nil {
		t.Fatal("accepted unknown id")
	}
	if m.client.CheckRedirect(httptest.NewRequest("GET", "https://evil.invalid/xx", nil), nil) == nil {
		t.Fatal("redirect")
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=3-" {
			t.Error("missing range")
		}
		w.Header().Set("Content-Range", "bytes 3-5/6")
		w.WriteHeader(206)
		fmt.Fprint(w, "def")
	}))
	defer srv.Close()
	m.client.Transport = srv.Client().Transport
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.WriteFile(filepath.Join(dir, "model.bin"), []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	f := fileSpec{Name: "model.bin", Size: 6, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("abcdef")))}
	if err := m.fetch(context.Background(), root, srv.URL, f, func(int64) {}); err != nil {
		t.Fatal(err)
	}
	f.SHA256 = strings.Repeat("0", 64)
	if m.fetch(context.Background(), root, srv.URL, f, func(int64) {}) == nil {
		t.Fatal("bad hash accepted")
	}
}

func TestManagerPauseResumePublishAndDelete(t *testing.T) {
	// The first connection stalls halfway through a file. Reopen the
	// manager on the same directory to prove the partial download survives.
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		switch r.Header.Get("Range") {
		case "":
			w.Header().Set("Content-Length", "6")
			fmt.Fprint(w, "abc")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "bytes=3-":
			w.Header().Set("Content-Range", "bytes 3-5/6")
			w.WriteHeader(http.StatusPartialContent)
			fmt.Fprint(w, "def")
		default:
			t.Errorf("unexpected range %q", r.Header.Get("Range"))
			http.Error(w, "bad range", 416)
		}
	}))
	t.Cleanup(server.Close)
	const id = "test-model"
	data := t.TempDir()
	open := func() (*Manager, <-chan Progress) {
		t.Helper()
		m, err := New(data, server.Client().Transport, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(m.Close)
		m.catalog.Mirrors = []string{server.URL}
		m.catalog.Models = []modelSpec{{ID: id, Repo: "fixture", Revision: "test", Files: []fileSpec{
			{Name: "model.bin", Size: 6, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("abcdef")))},
		}}}
		events, unsubscribe := m.Subscribe()
		t.Cleanup(unsubscribe)
		if err := m.Start(id); err != nil {
			t.Fatal(err)
		}
		return m, events
	}
	wait := func(ch <-chan Progress, state string, size int64) Progress {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for {
			select {
			case p := <-ch:
				if p.State == "failed" {
					t.Fatalf("download failed: %+v", p)
				}
				if p.State == state && p.Downloaded == size {
					return p
				}
			case <-deadline:
				t.Fatalf("timed out waiting for %s", state)
			}
		}
	}
	m, events := open()
	wait(events, "downloading", 3)
	if err := m.Cancel(id); err != nil {
		t.Fatal(err)
	}
	if wait(events, "paused", 3).Installed {
		t.Fatal("published partial model")
	}
	m.Close()
	m, events = open()
	if !wait(events, "installed", 6).Installed {
		t.Fatal("model not published")
	}
	if body, err := os.ReadFile(filepath.Join(m.path(id), "model.bin")); err != nil || string(body) != "abcdef" {
		t.Fatal("unexpected model contents", err)
	}
	if err := m.Delete(id); err != nil {
		t.Fatal(err)
	}
	wait(events, "available", 0)
	if _, err := os.Stat(m.path(id)); !os.IsNotExist(err) {
		t.Fatal("model still exists", err)
	}
}
