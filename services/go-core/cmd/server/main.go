package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/crosscourse"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/mcp"
	"github.com/dongruncoder/lecture-lens/go-core/internal/memory"
	"github.com/dongruncoder/lecture-lens/go-core/internal/rag"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/dongruncoder/lecture-lens/go-core/internal/server"
	"github.com/dongruncoder/lecture-lens/go-core/internal/skills"
	"github.com/dongruncoder/lecture-lens/go-core/internal/trace"
	"github.com/dongruncoder/lecture-lens/go-core/internal/worker"
)

func main() {
	var (
		port       = flag.Int("port", 0, "loopback port (0 selects a free port)")
		dataDir    = flag.String("data-dir", "", "local data directory for SQLite and media")
		noWorker   = flag.Bool("no-worker", false, "disable launching Python worker")
		workerCmd  = flag.String("worker-cmd", "uv", "command to launch Python worker")
		workerDir  = flag.String("worker-dir", "", "working directory of services/py-worker")
		watchStdin = flag.Bool("watch-stdin", false, "exit gracefully when parent closes stdin")
		mcpStdio   = flag.Bool("mcp-stdio", false, "run as MCP JSON-RPC 2.0 stdio server for Codex / MCP clients")
	)
	flag.Parse()

	dir := *dataDir
	if dir == "" {
		dir = os.Getenv("LECTURE_LENS_DATA_DIR")
	}
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".lecture-lens")
	}

	token := os.Getenv("LECTURE_LENS_TOKEN")
	if token == "" {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			fmt.Fprintln(os.Stderr, "token generation failed:", err)
			os.Exit(1)
		}
		token = hex.EncodeToString(buf)
	}

	store, err := db.Open(filepath.Join(dir, "lecture-lens.db"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "database initialization failed:", err)
		os.Exit(1)
	}
	defer func() { _ = store.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *mcpStdio {
		repository := repo.New(store)
		ragEng := rag.NewEngine(store, repository, nil)
		memStore := memory.NewCognitiveStore(store)
		skReg, _ := skills.NewRegistry(dir)
		tr := trace.NewTracer(store)
		mcpSrv := mcp.NewServer(repository, ragEng, memStore, skReg, tr)
		mcpSrv.SetCrossCourseProvider(crosscourse.NewAnalyzer(store, repository, ragEng, nil, tr))
		if err := mcpSrv.ServeStdio(ctx, os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "mcp stdio server exited:", err)
			os.Exit(1)
		}
		return
	}

	if *watchStdin {
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			stop()
		}()
	}

	wDir := *workerDir
	if wDir == "" {
		wDir = os.Getenv("LECTURE_LENS_WORKER_DIR")
	}
	sup := worker.NewSupervisor(worker.Config{
		Enabled: !*noWorker && wDir != "",
		Command: *workerCmd,
		Args:    []string{"run", "python", "-m", "app.main", "--watch-stdin"},
		WorkDir: wDir,
		Logs:    os.Stderr,
	})
	if !*noWorker && wDir != "" {
		if err := sup.Start(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "python worker degraded at startup:", err)
		}
	}
	defer func() { _ = sup.Stop(context.Background()) }()

	vault := secrets.NewVault()
	repository := repo.New(store)
	recoveredCount, _ := repository.RecoverInterruptedLectures(ctx)
	deepseekClient := llm.NewDeepSeekClient(os.Getenv("DEEPSEEK_BASE_URL"), repository)
	asrRouter := asr.NewHybridRouter(os.Getenv("CLOUD_ASR_BASE_URL"), sup, repository)
	api := server.New(server.Dependencies{
		Store:             store,
		Repo:              repository,
		DeepSeek:          deepseekClient,
		ASR:               asrRouter,
		Hub:               server.NewLiveHub(),
		Vault:             vault,
		Worker:            sup,
		DataDir:           dir,
		RecoveredLectures: recoveredCount,
		Token:             token,
		OnShutdown:        stop,
	})

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		fmt.Fprintln(os.Stderr, "loopback listen failed:", err)
		os.Exit(1)
	}
	actualPort := ln.Addr().(*net.TCPAddr).Port

	httpSrv := &http.Server{
		Handler:           api.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()

	banner, _ := json.Marshal(map[string]any{
		"event": "ready",
		"host":  "127.0.0.1",
		"port":  actualPort,
		"pid":   os.Getpid(),
	})
	_, _ = fmt.Fprintln(os.Stdout, string(banner))

	select {
	case <-ctx.Done():
	case err := <-serveErr:
		if err != nil {
			fmt.Fprintln(os.Stderr, "http server failed:", err)
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	_ = sup.Stop(shutdownCtx)
}
