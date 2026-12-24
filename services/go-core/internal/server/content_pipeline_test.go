//go:build contentpipeline

package server

import (
	"encoding/json"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
)

// Only scripts/smoke-content-pipeline.mjs launches this test binary. Use the
// persisted workspace, real handlers and indexer with a test-only HTTP peer.
func TestContentPipelineServer(t *testing.T) {
	dir, err := os.Getwd()
	if err != nil || !strings.HasPrefix(filepath.Base(dir), "ll-content-pipeline-") {
		t.Fatal("expected the temporary content fixture")
	}
	port := os.Getenv("LL_FIXTURE_PORT")
	target, err := net.ResolveTCPAddr("tcp4", "127.0.0.1:"+port)
	if err != nil || target.Port == 0 || os.Getenv("LECTURE_LENS_TOKEN") == "" {
		t.Fatal("missing loopback fixture or token")
	}
	data := filepath.Join(dir, "data")
	store, err := db.Open(filepath.Join(data, "lecture-lens.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	repository := repo.New(store)
	if _, err := repository.RecoverInterruptedLectures(t.Context()); err != nil {
		t.Fatal(err)
	}
	srv := New(Dependencies{Store: store, Repo: repository, DataDir: data, Token: os.Getenv("LECTURE_LENS_TOKEN")})
	srv.embeddingClient().SetTransport(embeddingFixtures{"vector.example": "http://" + target.String()})
	endpoint := httptest.NewServer(srv.Handler())
	defer endpoint.Close()
	addr := endpoint.Listener.Addr().(*net.TCPAddr)
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{
		"event": "ready", "host": addr.IP.String(), "port": addr.Port, "pid": os.Getpid(),
	}); err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
}
