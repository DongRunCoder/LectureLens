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
	"github.com/dongruncoder/lecture-lens/go-core/internal/workflow"
	"github.com/dongruncoder/lecture-lens/go-core/internal/workspace"
)

func main() {
	var (
		port         = flag.Int("port", 0, "loopback port (0 selects a free port)")
		dataDir      = flag.String("data-dir", "", "local data directory for SQLite and media")
		noWorker     = flag.Bool("no-worker", false, "disable launching Python worker")
		workerCmd    = flag.String("worker-cmd", "uv", "command to launch Python worker")
		workerDir    = flag.String("worker-dir", "", "working directory of services/py-worker")
		workerPython = flag.String("worker-python", "", "bundled Python executable for an installed application")
		watchStdin   = flag.Bool("watch-stdin", false, "exit gracefully when parent closes stdin")
		mcpStdio     = flag.Bool("mcp-stdio", false, "run as MCP JSON-RPC 2.0 stdio server for Codex / MCP clients")
		backupTo     = flag.String("backup-to", "", "write an offline backup archive")
		restoreFrom  = flag.String("restore-from", "", "restore an offline backup archive")
		checkData    = flag.Bool("check-workspace", false, "check workspace compatibility without migrating")
		prepareData  = flag.Bool("prepare-upgrade", false, "recover interrupted restore and check compatibility without migrating")
		leaseData    = flag.Bool("workspace-lease", false, "prepare and protect the workspace until stdin closes")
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
	dir, err := filepath.Abs(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	modeCount := 0
	for _, selected := range []bool{*backupTo != "", *restoreFrom != "", *checkData, *prepareData, *leaseData, *mcpStdio} {
		if selected {
			modeCount++
		}
	}
	if modeCount > 1 {
		fmt.Fprintln(os.Stderr, "choose one workspace operation or MCP service")
		os.Exit(1)
	}
	if *backupTo != "" || *restoreFrom != "" {
		report, err := workspace.RunBackup(ctx, dir, *backupTo, *restoreFrom)
		if err == nil {
			err = json.NewEncoder(os.Stdout).Encode(report)
		}
		if err != nil {
			fail(err)
		}
		return
	}
	if *checkData || *prepareData {
		report, err := workspace.Check(ctx, dir, *prepareData)
		if err == nil && *checkData && report.PendingUpgrade {
			err = errors.New("当前版本必须先迁移工作区，无法只回滚程序文件")
		}
		if err == nil {
			err = json.NewEncoder(os.Stdout).Encode(report)
		}
		if err != nil {
			fail(err)
		}
		return
	}
	store, unlock, compatibility, err := workspace.Open(ctx, dir)
	if err != nil {
		fail(fmt.Errorf("工作区初始化失败: %w", err))
	}
	defer unlock()
	if *leaseData {
		if err := store.Close(); err != nil {
			fail(err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(compatibility); err != nil {
			fail(err)
		}
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			stop()
		}()
		<-ctx.Done()
		return
	}
	defer func() { _ = store.Close() }()
	if compatibility.BackupPath != "" {
		fmt.Fprintln(os.Stderr, "升级前备份:", compatibility.BackupPath)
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

	if *mcpStdio {
		repository := repo.New(store)
		ragEng := rag.NewEngine(store, repository, nil)
		memStore := memory.NewCognitiveStore(store)
		skReg, _ := skills.NewRegistry(dir)
		if skReg != nil {
			skReg.BindEvolution(store.DB())
		}
		tr := trace.NewTracer(store)
		mcpSrv := mcp.NewServer(repository, ragEng, memStore, skReg, tr)
		mcpSrv.Version = server.Version
		mcpSrv.EnableSkillReload()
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
	command := *workerCmd
	workerArgs := []string{"run", "python", "-m", "app.main", "--watch-stdin"}
	if *workerPython != "" {
		command = *workerPython
		workerArgs = []string{"-E", "-s", "-B", "-u", "-X", "utf8", "-m", "app.main", "--watch-stdin"}
	}
	if err := os.Setenv("LECTURE_LENS_DATA_DIR", dir); err != nil {
		fail(err)
	}
	if err := os.Setenv("LECTURE_LENS_VERSION", server.Version); err != nil {
		fail(err)
	}
	sup := worker.NewSupervisor(worker.Config{
		Enabled: !*noWorker && wDir != "",
		Command: command,
		Args:    workerArgs,
		WorkDir: wDir,
		Logs:    os.Stderr,
	})
	vault := secrets.NewVault()
	repository := repo.New(store)
	recoveredCount, _ := repository.RecoverInterruptedLectures(ctx)
	deepseekClient := llm.NewDeepSeekClient(os.Getenv("DEEPSEEK_BASE_URL"), repository)
	asrRouter := asr.NewHybridRouter(os.Getenv("CLOUD_ASR_BASE_URL"), sup, repository)
	if err := workflow.Recover(ctx, store); err != nil {
		fail(err)
	}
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
	if err := api.RecoverRecordedAudio(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "部分录音暂存仍待恢复:", err)
	}

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		fmt.Fprintln(os.Stderr, "loopback listen failed:", err)
		os.Exit(1)
	}
	actualPort := ln.Addr().(*net.TCPAddr).Port

	httpSrv := &http.Server{
		Handler:           api.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}

	serveErr := make(chan error, 1)
	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()
	contentDone := make(chan struct{})
	go func() {
		defer close(contentDone)
		api.RunContentProcessing(ctx)
	}()
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		sup.Run(ctx, api.WakeWorkerProcessing)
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
	stop()
	_ = httpSrv.Shutdown(shutdownCtx)
	select {
	case <-contentDone:
	case <-shutdownCtx.Done():
	}
	<-workerDone
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
