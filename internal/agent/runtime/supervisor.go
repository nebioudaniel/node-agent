package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// State is the supervisor lifecycle state.
type State string

const (
	StateStopped State = "stopped"
	StateLoading State = "loading"
	StateReady   State = "ready"
	StateFailed  State = "failed"
)

const (
	defaultHealthInterval = 500 * time.Millisecond
	defaultHealthTimeout  = 120 * time.Second
	defaultStopGrace      = 5 * time.Second
	defaultRestartDelay   = 500 * time.Millisecond
	healthRequestTimeout  = 2 * time.Second
	maxCrashes            = 3
)

// Supervisor owns one llama-server child process. Start launches it and a
// background loop waits for /health, restarts it on unexpected exits (at most
// maxCrashes times), and kills the whole process group on Stop or context
// cancellation.
type Supervisor struct {
	binary string
	logger *slog.Logger
	client *http.Client

	// Tunables (tests set smaller values).
	healthInterval time.Duration
	healthTimeout  time.Duration
	stopGrace      time.Duration
	restartDelay   time.Duration

	mu      sync.Mutex
	state   State
	model   string
	baseURL string
	cmd     *exec.Cmd
	cancel  context.CancelFunc
	done    chan struct{}
}

// NewSupervisor returns a supervisor that runs binary. An empty binary means
// "llama-server".
func NewSupervisor(binary string) *Supervisor {
	if binary == "" {
		binary = "llama-server"
	}
	return &Supervisor{
		binary:         binary,
		logger:         slog.Default(),
		client:         &http.Client{Timeout: healthRequestTimeout},
		healthInterval: defaultHealthInterval,
		healthTimeout:  defaultHealthTimeout,
		stopGrace:      defaultStopGrace,
		restartDelay:   defaultRestartDelay,
		state:          StateStopped,
	}
}

// State returns the current lifecycle state.
func (s *Supervisor) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// BaseURL returns the current llama-server base URL (for example
// "http://127.0.0.1:49321"), or "" when no process is running.
func (s *Supervisor) BaseURL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.baseURL
}

// LoadedModels returns the model name while llama-server is ready, and nil
// otherwise. The heartbeat uses it so the coordinator's LoadedModels reflects
// the actual process state instead of a stale guess.
func (s *Supervisor) LoadedModels() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != StateReady || s.model == "" {
		return nil
	}
	return []string{s.model}
}

// Model returns the name of the model the supervisor is currently starting or
// serving, or "" when it is stopped. It is kept on failure so the agent can
// report which model failed.
func (s *Supervisor) Model() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}

// Start launches llama-server for modelPath and returns immediately. The
// supervisor then polls /health and transitions loading -> ready. It refuses to
// start if a process is already loading or ready. The supplied context governs
// the whole lifetime: canceling it stops the child.
func (s *Supervisor) Start(ctx context.Context, modelPath, name string, threads, ctxSize int) error {
	if modelPath == "" {
		return errors.New("model path is empty")
	}
	if threads <= 0 {
		return errors.New("threads must be > 0")
	}
	if ctxSize <= 0 {
		return errors.New("context size must be > 0")
	}

	s.mu.Lock()
	if s.state == StateLoading || s.state == StateReady {
		s.mu.Unlock()
		return errors.New("supervisor already running")
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.cancel = cancel
	s.done = done
	s.state = StateLoading
	s.model = name
	s.baseURL = ""
	s.mu.Unlock()

	s.logger.Info("starting llama-server", "model", name, "path", modelPath, "threads", threads, "ctx", ctxSize)
	go s.run(runCtx, done, modelSpec{
		modelPath: modelPath,
		name:      name,
		threads:   threads,
		ctxSize:   ctxSize,
	})
	return nil
}

// Stop asks llama-server to exit with SIGINT, waits up to timeout for the whole
// process group to leave, then sends SIGKILL. It also stops the restart loop and
// blocks until the supervisor has finished. It is safe to call more than once.
func (s *Supervisor) Stop(timeout time.Duration) {
	if timeout <= 0 {
		timeout = defaultStopGrace
	}

	s.mu.Lock()
	s.stopGrace = timeout
	cancel := s.cancel
	done := s.done
	s.mu.Unlock()

	if cancel == nil {
		return
	}
	cancel()
	if done != nil {
		<-done
	}

	s.mu.Lock()
	s.state = StateStopped
	s.model = ""
	s.baseURL = ""
	s.cancel = nil
	s.done = nil
	s.mu.Unlock()
}

type modelSpec struct {
	modelPath string
	name      string
	threads   int
	ctxSize   int
}

type readyResult int

const (
	resultReady readyResult = iota
	resultExited
	resultCanceled
	resultTimeout
)

func (s *Supervisor) run(ctx context.Context, done chan struct{}, spec modelSpec) {
	defer close(done)

	crashes := 0
	for {
		if ctx.Err() != nil {
			s.setState(StateStopped)
			return
		}

		port, err := freePort()
		if err != nil {
			s.fail(fmt.Errorf("allocate llama-server port: %w", err))
			return
		}
		baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)

		cmd := exec.Command(s.binary,
			"-m", spec.modelPath,
			"--host", "127.0.0.1",
			"--port", strconv.Itoa(port),
			"-c", strconv.Itoa(spec.ctxSize),
			"-t", strconv.Itoa(spec.threads),
		)
		// Own process group so one signal reaches llama-server and any helpers
		// it starts. Kill(-pid) then targets the whole group.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard

		if err := cmd.Start(); err != nil {
			crashes++
			s.fail(fmt.Errorf("start llama-server: %w", err))
			if ctx.Err() != nil {
				s.setState(StateStopped)
				return
			}
			if crashes >= maxCrashes {
				s.setState(StateFailed)
				return
			}
			if !s.waitRestart(ctx, crashes) {
				s.setState(StateStopped)
				return
			}
			s.setState(StateLoading)
			continue
		}

		s.setRunning(cmd, baseURL)
		s.logger.Info("llama-server started", "model", spec.name, "pid", cmd.Process.Pid, "base_url", baseURL)

		waitCh := make(chan error, 1)
		go func() { waitCh <- cmd.Wait() }()

		result, waitErr := s.waitReady(ctx, baseURL, waitCh)
		switch result {
		case resultReady:
			s.setState(StateReady)
			s.logger.Info("llama-server ready", "model", spec.name, "base_url", baseURL)

			select {
			case err := <-waitCh:
				if ctx.Err() != nil {
					s.setState(StateStopped)
					return
				}
				crashes++
				s.fail(fmt.Errorf("llama-server exited: %v", err))
			case <-ctx.Done():
				s.terminateGroup(cmd, waitCh)
				s.setState(StateStopped)
				return
			}
		case resultCanceled:
			s.terminateGroup(cmd, waitCh)
			s.setState(StateStopped)
			return
		case resultExited:
			crashes++
			s.fail(fmt.Errorf("llama-server exited before ready: %v", waitErr))
		case resultTimeout:
			crashes++
			s.fail(fmt.Errorf("llama-server not healthy within %s", s.healthTimeout))
			s.terminateGroup(cmd, waitCh)
		}

		if ctx.Err() != nil {
			s.setState(StateStopped)
			return
		}
		if crashes >= maxCrashes {
			s.logger.Error("llama-server failed too many times", "model", spec.name, "crashes", crashes)
			s.setState(StateFailed)
			return
		}

		s.logger.Warn("llama-server crashed; restarting", "model", spec.name, "crashes", crashes)
		if !s.waitRestart(ctx, crashes) {
			s.setState(StateStopped)
			return
		}
		s.setState(StateLoading)
	}
}

// waitReady polls /health every healthInterval until it returns 200, the
// process exits, the context is canceled, or healthTimeout elapses.
func (s *Supervisor) waitReady(ctx context.Context, baseURL string, waitCh <-chan error) (readyResult, error) {
	deadline := time.NewTimer(s.healthTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(s.healthInterval)
	defer ticker.Stop()

	for {
		if s.healthy(ctx, baseURL) {
			return resultReady, nil
		}
		select {
		case <-ctx.Done():
			return resultCanceled, ctx.Err()
		case err := <-waitCh:
			if ctx.Err() != nil {
				return resultCanceled, ctx.Err()
			}
			return resultExited, err
		case <-deadline.C:
			return resultTimeout, fmt.Errorf("not healthy within %s", s.healthTimeout)
		case <-ticker.C:
		}
	}
}

func (s *Supervisor) healthy(ctx context.Context, baseURL string) bool {
	reqCtx, cancel := context.WithTimeout(ctx, healthRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, baseURL+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode == http.StatusOK
}

// terminateGroup sends SIGINT to the process group, waits up to stopGrace, then
// sends SIGKILL. waitCh must be the channel used for cmd.Wait.
func (s *Supervisor) terminateGroup(cmd *exec.Cmd, waitCh <-chan error) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	grace := s.grace()
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
	select {
	case <-waitCh:
		return
	case <-time.After(grace):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-waitCh
	}
}

func (s *Supervisor) waitRestart(ctx context.Context, crashes int) bool {
	delay := s.restartDelay
	for i := 1; i < crashes; i++ {
		delay *= 2
		if delay > 5*time.Second {
			delay = 5 * time.Second
			break
		}
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (s *Supervisor) grace() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopGrace <= 0 {
		return defaultStopGrace
	}
	return s.stopGrace
}

func (s *Supervisor) setState(state State) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = state
	if state == StateStopped || state == StateFailed {
		s.baseURL = ""
	}
}

func (s *Supervisor) setRunning(cmd *exec.Cmd, baseURL string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cmd = cmd
	s.baseURL = baseURL
}

func (s *Supervisor) fail(err error) {
	s.logger.Error("llama-server failure", "err", err)
	s.setState(StateFailed)
}

// freePort asks the kernel for a free 127.0.0.1 port and releases it. There is a
// small race between release and the child's bind, which is acceptable here.
func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}
