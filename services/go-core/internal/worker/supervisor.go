package worker

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"time"
)

type WorkerError struct {
	Status  int
	Code    string
	Message string
}

func (e *WorkerError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("worker error (%d: %s)", e.Status, e.Code)
}

type Config struct {
	Enabled        bool
	Command        string
	Args           []string
	WorkDir        string
	StartupTimeout time.Duration
	Logs           io.Writer
}

type Status struct {
	State        string          `json:"state"`
	Port         int             `json:"port,omitempty"`
	PID          int             `json:"pid,omitempty"`
	Capabilities map[string]bool `json:"capabilities,omitempty"`
	LastError    string          `json:"last_error,omitempty"`
}

type readyBanner struct {
	Event        string          `json:"event"`
	Host         string          `json:"host"`
	Port         int             `json:"port"`
	Capabilities map[string]bool `json:"capabilities"`
}

type Supervisor struct {
	cfg     Config
	client  *http.Client
	mu      sync.RWMutex
	status  Status
	token   string
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stopped bool
	done    chan struct{}
}

func NewSupervisor(cfg Config) *Supervisor {
	if cfg.StartupTimeout <= 0 {
		cfg.StartupTimeout = 20 * time.Second
	}
	if cfg.Logs == nil {
		cfg.Logs = os.Stderr
	}
	state := "disabled"
	if cfg.Enabled {
		state = "stopped"
	}
	return &Supervisor{
		cfg:    cfg,
		client: &http.Client{Timeout: 3 * time.Second},
		status: Status{State: state},
	}
}

func generateToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func (s *Supervisor) Start(ctx context.Context) error {
	if !s.cfg.Enabled {
		return nil
	}
	token, err := generateToken()
	if err != nil {
		return fmt.Errorf("generate worker token: %w", err)
	}

	s.mu.Lock()
	s.stopped = false
	s.token = token
	s.status = Status{State: "starting"}
	s.mu.Unlock()

	cmd := exec.Command(s.cfg.Command, s.cfg.Args...)
	cmd.Dir = s.cfg.WorkDir
	cmd.Env = append(os.Environ(), "PY_WORKER_TOKEN="+token, "PYTHONUNBUFFERED=1")
	configureCmd(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return s.failStart("stdin pipe failed")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return s.failStart("stdout pipe failed")
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return s.failStart("stderr pipe failed")
	}

	if err := cmd.Start(); err != nil {
		return s.failStart("worker process launch failed")
	}
	done := make(chan struct{})
	s.mu.Lock()
	s.cmd = cmd
	s.stdin = stdin
	s.done = done
	s.status.PID = cmd.Process.Pid
	s.mu.Unlock()

	go s.pipeStderr(stderr)
	readyCh := make(chan readyBanner, 1)
	errCh := make(chan error, 1)
	go s.readReady(stdout, readyCh, errCh)
	go s.watchExit(cmd, done)

	timer := time.NewTimer(s.cfg.StartupTimeout)
	defer timer.Stop()

	select {
	case banner := <-readyCh:
		if banner.Host != "127.0.0.1" || banner.Port <= 0 || banner.Port > 65535 {
			_ = s.Stop(context.Background())
			return s.failStart("worker returned invalid loopback port")
		}
		s.mu.Lock()
		s.status = Status{
			State:        "ready",
			Port:         banner.Port,
			PID:          cmd.Process.Pid,
			Capabilities: banner.Capabilities,
		}
		s.mu.Unlock()
		return nil
	case err := <-errCh:
		_ = s.Stop(context.Background())
		return s.failStart(err.Error())
	case <-done:
		return s.failStart("worker exited before becoming ready")
	case <-timer.C:
		_ = s.Stop(context.Background())
		return s.failStart("worker startup timed out")
	case <-ctx.Done():
		_ = s.Stop(context.Background())
		return ctx.Err()
	}
}

func (s *Supervisor) failStart(msg string) error {
	s.mu.Lock()
	s.status = Status{State: "degraded", LastError: msg}
	s.mu.Unlock()
	return errors.New(msg)
}

func (s *Supervisor) pipeStderr(r io.Reader) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fmt.Fprintln(s.cfg.Logs, "[py-worker]", scanner.Text())
	}
}

func (s *Supervisor) readReady(r io.Reader, readyCh chan<- readyBanner, errCh chan<- error) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		var b readyBanner
		if json.Unmarshal(scanner.Bytes(), &b) == nil && b.Event == "ready" {
			readyCh <- b
			_, _ = io.Copy(io.Discard, r)
			return
		}
	}
	errCh <- errors.New("worker stdout closed without ready banner")
}

func (s *Supervisor) watchExit(cmd *exec.Cmd, done chan struct{}) {
	_ = cmd.Wait()
	close(done)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.stopped && s.cmd == cmd {
		s.status = Status{State: "degraded", LastError: "worker exited unexpectedly"}
	}
}

func (s *Supervisor) Status() Status {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.status
}

func (s *Supervisor) HealthCheck(ctx context.Context) bool {
	s.mu.RLock()
	state, port, token := s.status.State, s.status.Port, s.token
	s.mu.RUnlock()
	if state != "ready" || port <= 0 {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/healthz", port), nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func (s *Supervisor) PostJSON(ctx context.Context, path string, payload any, out any) error {
	return s.PostJSONWithHeaders(ctx, path, payload, nil, out)
}

func (s *Supervisor) PostJSONWithHeaders(ctx context.Context, path string, payload any, headers map[string]string, out any) error {
	s.mu.RLock()
	state, port, token := s.status.State, s.status.Port, s.token
	s.mu.RUnlock()
	if state != "ready" || port <= 0 {
		return &WorkerError{Status: http.StatusServiceUnavailable, Code: "worker_unavailable", Message: "Python Worker 未就绪。"}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}

	timeout := 90 * time.Second
	if path == "/v1/documents/parse" {
		timeout = 180 * time.Second
	}
	longClient := &http.Client{Timeout: timeout}
	resp, err := longClient.Do(req)
	if err != nil {
		return &WorkerError{Status: http.StatusBadGateway, Code: "worker_unreachable", Message: "无法连接本地 Python Worker。"}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		var detail struct {
			Detail any    `json:"detail"`
			Code   string `json:"code"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&detail)
		code := detail.Code
		msg := "Python Worker 处理失败。"
		if m, ok := detail.Detail.(map[string]any); ok {
			if c, ok := m["code"].(string); ok && c != "" {
				code = c
			}
			if s, ok := m["message"].(string); ok && s != "" {
				msg = s
			}
		} else if s, ok := detail.Detail.(string); ok && s != "" {
			code = s
		}
		if code == "" {
			code = "worker_error"
		}
		return &WorkerError{Status: resp.StatusCode, Code: code, Message: msg}
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8*1024*1024)).Decode(out)
}

func (s *Supervisor) Stop(ctx context.Context) error {
	s.mu.Lock()
	s.stopped = true
	cmd, stdin, done := s.cmd, s.stdin, s.done
	port, token := s.status.Port, s.token
	s.mu.Unlock()

	if cmd == nil {
		return nil
	}
	if port > 0 && token != "" {
		reqCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		if req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/shutdown", port), nil); err == nil {
			req.Header.Set("Authorization", "Bearer "+token)
			if resp, err := s.client.Do(req); err == nil {
				_ = resp.Body.Close()
			}
		}
		cancel()
	}
	if stdin != nil {
		_ = stdin.Close()
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		if cmd.Process != nil {
			killProcessTree(cmd.Process.Pid)
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
	s.mu.Lock()
	s.status = Status{State: "stopped"}
	s.cmd = nil
	s.mu.Unlock()
	return nil
}
