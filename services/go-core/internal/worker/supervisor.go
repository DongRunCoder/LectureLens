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
	Version      string          `json:"version,omitempty"`
	State        string          `json:"state"`
	Port         int             `json:"port,omitempty"`
	PID          int             `json:"pid,omitempty"`
	Capabilities map[string]bool `json:"capabilities,omitempty"`
	LastError    string          `json:"last_error,omitempty"`
}

type readyBanner struct {
	Version      string          `json:"version,omitempty"`
	Event        string          `json:"event"`
	Host         string          `json:"host"`
	Port         int             `json:"port"`
	PID          int             `json:"pid"`
	Capabilities map[string]bool `json:"capabilities"`
}

type Supervisor struct {
	cfg      Config
	client   *http.Client
	runMu    sync.Mutex
	mu       sync.RWMutex
	status   Status
	token    string
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	stopped  bool
	done     chan struct{}
	lifetime context.Context
	cancel   context.CancelFunc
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
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &Supervisor{
		cfg:    cfg,
		client: &http.Client{Transport: transport, Timeout: 3 * time.Second, CheckRedirect: noRedirect},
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

// Run supervises the worker for the lifetime of ctx. Only this loop starts or
// stops children, so cancellation and a failed startup cannot spawn a second worker.
func (s *Supervisor) Run(ctx context.Context, onReady func()) {
	if !s.cfg.Enabled || !s.runMu.TryLock() {
		return
	}
	defer s.runMu.Unlock()
	delay := 500 * time.Millisecond
	for ctx.Err() == nil {
		err := s.start(ctx)
		if err == nil {
			started := time.Now()
			if onReady != nil {
				onReady()
			}
			if err = s.monitor(ctx); err != nil {
				_ = s.stop(context.Background())
				s.failStart(err.Error())
			}
			if time.Since(started) >= 30*time.Second {
				delay = 500 * time.Millisecond
			}
		}
		if ctx.Err() != nil {
			_ = s.stop(context.Background())
			return
		}
		if err != nil {
			fmt.Fprintln(s.cfg.Logs, "[py-worker]", err)
		}
		// A child that did not exit after termination must never overlap the next generation.
		s.mu.RLock()
		done := s.done
		s.mu.RUnlock()
		if done != nil {
			select {
			case <-done:
			case <-ctx.Done():
				_ = s.stop(context.Background())
				return
			}
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
		delay = min(delay*2, 15*time.Second)
	}
}

func (s *Supervisor) start(ctx context.Context) error {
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
	lifetime, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.cmd = cmd
	s.stdin = stdin
	s.done = done
	s.lifetime = lifetime
	s.cancel = cancel
	s.status.PID = cmd.Process.Pid
	s.mu.Unlock()

	go s.pipeStderr(stderr)
	readyCh := make(chan readyBanner, 1)
	errCh := make(chan error, 1)
	go s.readReady(stdout, readyCh, errCh)
	go s.watchExit(cmd, done, cancel)
	startup, cancelStartup := context.WithTimeout(lifetime, s.cfg.StartupTimeout)
	defer cancelStartup()

	select {
	case banner := <-readyCh:
		if banner.Host != "127.0.0.1" || banner.Port <= 0 || banner.Port > 65535 || banner.PID <= 0 {
			_ = s.stop(context.Background())
			return s.failStart("worker returned invalid loopback port")
		}
		// A stdout banner alone cannot establish that the new worker can serve requests.
		if !s.waitHealthy(startup, banner.Port, token) {
			_ = s.stop(context.Background())
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return s.failStart("worker did not answer authenticated health checks during startup")
		}
		s.mu.Lock()
		select {
		case <-lifetime.Done():
			s.mu.Unlock()
			return s.failStart("worker exited before becoming ready")
		default:
		}
		s.status = Status{
			Version:      banner.Version,
			State:        "ready",
			Port:         banner.Port,
			PID:          banner.PID,
			Capabilities: banner.Capabilities,
		}
		s.mu.Unlock()
		return nil
	case err := <-errCh:
		_ = s.stop(context.Background())
		return s.failStart(err.Error())
	case <-done:
		return s.failStart("worker exited before becoming ready")
	case <-startup.Done():
		_ = s.stop(context.Background())
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return s.failStart("worker startup timed out or exited before becoming ready")
	}
}

func (s *Supervisor) waitHealthy(ctx context.Context, port int, token string) bool {
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if s.health(ctx, port, token) {
			return true
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return false
		}
	}
	return false
}

func (s *Supervisor) monitor(ctx context.Context) error {
	s.mu.RLock()
	done, port, token, lifetime := s.done, s.status.Port, s.token, s.lifetime
	s.mu.RUnlock()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	misses := 0
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-done:
			return nil
		case <-ticker.C:
			probe, cancel := context.WithTimeout(lifetime, 1500*time.Millisecond)
			healthy := s.health(probe, port, token)
			cancel()
			if healthy {
				misses = 0
				continue
			}
			misses++
			if misses >= 3 && ctx.Err() == nil {
				return errors.New("worker stopped answering health checks")
			}
		}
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

func (s *Supervisor) watchExit(cmd *exec.Cmd, done chan struct{}, cancel context.CancelFunc) {
	_ = cmd.Wait()
	cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.stopped && s.cmd == cmd {
		s.status = Status{State: "degraded", LastError: "worker exited unexpectedly"}
	}
	close(done)
}

func (s *Supervisor) Status() Status {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.status
}

func (s *Supervisor) HealthCheck(ctx context.Context) bool {
	s.mu.RLock()
	state, port, token, lifetime := s.status.State, s.status.Port, s.token, s.lifetime
	s.mu.RUnlock()
	if state != "ready" || port <= 0 {
		return false
	}
	return s.health(ctx, port, token) && lifetime.Err() == nil
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (s *Supervisor) health(ctx context.Context, port int, token string) bool {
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
	var reply struct {
		Status string `json:"status"`
	}
	return resp.StatusCode == http.StatusOK &&
		json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&reply) == nil && reply.Status == "ok"
}

func (s *Supervisor) PostJSON(ctx context.Context, path string, payload any, out any) error {
	return s.PostJSONWithHeaders(ctx, path, payload, nil, out)
}

func (s *Supervisor) PostJSONWithHeaders(ctx context.Context, path string, payload any, headers map[string]string, out any) error {
	s.mu.RLock()
	state, port, token, lifetime := s.status.State, s.status.Port, s.token, s.lifetime
	s.mu.RUnlock()
	if state != "ready" || port <= 0 {
		return unavailable()
	}
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	detach := context.AfterFunc(lifetime, cancel)
	defer detach()
	if lifetime.Err() != nil {
		return unavailable()
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), bytes.NewReader(body))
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
	if path == "/v1/asr/split" {
		timeout = 10 * time.Minute
	}
	if path == "/v1/documents/parse" {
		timeout = 180 * time.Second
	}
	longClient := &http.Client{Transport: s.client.Transport, Timeout: timeout, CheckRedirect: noRedirect}
	resp, err := longClient.Do(req)
	if err != nil {
		if lifetime.Err() != nil {
			return unavailable()
		}
		return &WorkerError{Status: http.StatusBadGateway, Code: "worker_unreachable", Message: "无法连接本地 Python Worker。"}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		var detail struct {
			Detail any    `json:"detail"`
			Code   string `json:"code"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&detail)
		if lifetime.Err() != nil {
			return unavailable()
		}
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
		_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	} else {
		err = json.NewDecoder(io.LimitReader(resp.Body, 8*1024*1024)).Decode(out)
	}
	if lifetime.Err() != nil {
		return unavailable()
	}
	return err
}

func unavailable() *WorkerError {
	return &WorkerError{Status: http.StatusServiceUnavailable, Code: "worker_unavailable", Message: "Python Worker 未就绪。"}
}

func (s *Supervisor) stop(ctx context.Context) error {
	s.mu.Lock()
	s.stopped = true
	cmd, stdin, done := s.cmd, s.stdin, s.done
	port, token, cancelLifetime := s.status.Port, s.token, s.cancel
	s.status = Status{State: "stopping"}
	s.mu.Unlock()

	if cmd == nil {
		s.mu.Lock()
		s.status = Status{State: "stopped"}
		s.mu.Unlock()
		return nil
	}
	cancelLifetime()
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
			_ = cmd.Process.Kill()
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			return errors.New("worker did not exit after termination")
		}
	}
	s.mu.Lock()
	s.status = Status{State: "stopped"}
	s.cmd = nil
	s.stdin = nil
	s.done = nil
	s.token = ""
	s.lifetime = nil
	s.cancel = nil
	s.mu.Unlock()
	return nil
}
