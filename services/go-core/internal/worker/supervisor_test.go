package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkerProcessFixture(t *testing.T) {
	for i, argument := range os.Args {
		if argument != "--" || len(os.Args) != i+3 {
			continue
		}
		mode, dir := os.Args[i+1], os.Args[i+2]
		fixture, err := os.OpenFile(filepath.Join(dir, "first-start"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		first := err == nil
		if first {
			_, _ = fmt.Fprintln(fixture, os.Getpid())
			_ = fixture.Close()
		} else if !os.IsExist(err) {
			t.Fatal(err)
		}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		mux := http.NewServeMux()
		mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+os.Getenv("PY_WORKER_TOKEN") {
				http.Error(w, "missing worker token", http.StatusUnauthorized)
				return
			}
			if first && mode == "announces-unready" {
				http.Error(w, "unready", http.StatusServiceUnavailable)
				return
			}
			if first {
				if _, err := os.Stat(filepath.Join(dir, "stall")); err == nil {
					<-r.Context().Done()
					return
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "pid": os.Getpid()})
		})
		mux.HandleFunc("POST /work", func(w http.ResponseWriter, r *http.Request) {
			if first {
				<-r.Context().Done()
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"pid": os.Getpid()})
		})
		mux.HandleFunc("POST /shutdown", func(http.ResponseWriter, *http.Request) {})
		_ = json.NewEncoder(os.Stdout).Encode(readyBanner{
			Event: "ready", Host: "127.0.0.1", PID: os.Getpid(),
			Port: listener.Addr().(*net.TCPAddr).Port,
		})
		go func() {
			_, _ = os.Stdin.Read(make([]byte, 1))
			os.Exit(0)
		}()
		_ = http.Serve(listener, mux)
		t.Fatal("fixture worker should exit through stdin")
	}
}

func startWorkerFixture(t *testing.T, mode string) (*Supervisor, <-chan Status, string) {
	t.Helper()
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	s := NewSupervisor(Config{
		Enabled: true, Command: os.Args[0], WorkDir: dir, StartupTimeout: 3 * time.Second,
		Args: []string{"-test.run=^TestWorkerProcessFixture$", "--", mode, dir},
	})
	ready := make(chan Status, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Run(ctx, func() { ready <- s.Status() })
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(12 * time.Second):
			t.Error("worker supervisor did not stop")
		}
	})
	return s, ready, dir
}

func awaitWorkerFixture(t *testing.T, ready <-chan Status) Status {
	t.Helper()
	select {
	case status := <-ready:
		return status
	case <-time.After(24 * time.Second):
		t.Fatal("worker did not become ready")
		return Status{}
	}
}

func TestWorkerBannerAloneDoesNotPublishUnreadyProcess(t *testing.T) {
	s, ready, dir := startWorkerFixture(t, "announces-unready")
	report := awaitWorkerFixture(t, ready)
	first, err := os.ReadFile(filepath.Join(dir, "first-start"))
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(report.PID, "\n") == string(first) || !s.HealthCheck(context.Background()) {
		t.Fatalf("announcing an unhealthy port made it ready: %+v", report)
	}
}

func TestWorkerLivenessRestartsHungHTTPAndCancelsPreviousCalls(t *testing.T) {
	s, ready, dir := startWorkerFixture(t, "restarts-unresponsive")
	first := awaitWorkerFixture(t, ready)
	if err := os.WriteFile(filepath.Join(dir, "stall"), []byte("stop answering health"), 0o600); err != nil {
		t.Fatal(err)
	}
	inflight := make(chan error, 1)
	go func() { inflight <- s.PostJSON(context.Background(), "/work", nil, &map[string]int{}) }()
	second := awaitWorkerFixture(t, ready)
	if first.PID == second.PID {
		t.Fatalf("unresponsive process %d was reused", first.PID)
	}
	select {
	case err := <-inflight:
		if err == nil {
			t.Fatal("previous worker request unexpectedly succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("request to the previous worker did not finish")
	}
	var out map[string]int
	if err := s.PostJSON(context.Background(), "/work", nil, &out); err != nil || out["pid"] != second.PID {
		t.Fatalf("replacement worker did not answer: %v %v", out, err)
	}
}
