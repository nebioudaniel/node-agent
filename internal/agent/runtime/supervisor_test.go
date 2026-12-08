//go:build !windows

package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeLlama is built once in TestMain and used as the "llama-server" binary.
var fakeLlama string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fake-llama-*")
	if err != nil {
		panic(err)
	}
	src := filepath.Join(dir, "main.go")
	if err := os.WriteFile(src, []byte(fakeLlamaSource), 0o644); err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module fakellama\n\ngo 1.26\n"), 0o644); err != nil {
		panic(err)
	}

	bin := filepath.Join(dir, "llama-server")
	cmd := exec.Command("go", "build", "-o", bin, ".")
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		panic(fmt.Sprintf("build fake llama-server: %v", err))
	}
	fakeLlama = bin

	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

const fakeLlamaSource = `package main

import (
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"
)

func main() {
	model := flag.String("m", "", "model")
	host := flag.String("host", "127.0.0.1", "host")
	port := flag.Int("port", 0, "port")
	flag.Int("c", 0, "ctx")
	flag.Int("t", 0, "threads")
	flag.Parse()
	_ = model

	mode := os.Getenv("FAKE_LLAMA_MODE")

	if f := os.Getenv("FAKE_LLAMA_COUNT_FILE"); f != "" {
		if fh, err := os.OpenFile(f, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			fmt.Fprintln(fh, os.Getpid())
			fh.Close()
		}
	}
	if f := os.Getenv("FAKE_LLAMA_PID_FILE"); f != "" {
		_ = os.WriteFile(f, []byte(strconv.Itoa(os.Getpid())), 0o644)
	}

	if mode == "crash" {
		os.Exit(1)
	}
	if mode == "crash-once" {
		marker := os.Getenv("FAKE_LLAMA_MARKER_FILE")
		if marker != "" {
			if _, err := os.Stat(marker); os.IsNotExist(err) {
				_ = os.WriteFile(marker, []byte("1"), 0o644)
				os.Exit(1)
			}
		}
	}

	start := time.Now()
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if mode == "slowready" && time.Since(start) < 700*time.Millisecond {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	srv := &http.Server{Addr: net.JoinHostPort(*host, strconv.Itoa(*port)), Handler: mux}
	if mode == "crash-after-ready" {
		go func() {
			time.Sleep(300 * time.Millisecond)
			os.Exit(1)
		}()
	}
	if err := srv.ListenAndServe(); err != nil {
		os.Exit(2)
	}
}
`

func newTestSupervisor() *Supervisor {
	s := NewSupervisor(fakeLlama)
	s.logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	s.client = &http.Client{Timeout: time.Second}
	s.healthInterval = 50 * time.Millisecond
	s.healthTimeout = 15 * time.Second
	s.stopGrace = 2 * time.Second
	s.restartDelay = 100 * time.Millisecond
	return s
}

func waitState(t *testing.T, s *Supervisor, want State, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if s.State() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("state = %s, want %s after %s", s.State(), want, timeout)
}

func startCount(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatalf("read start count: %v", err)
	}
	return len(strings.Fields(string(data)))
}

func waitStartCount(t *testing.T, path string, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if startCount(t, path) >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("start count = %d, want >= %d after %s", startCount(t, path), want, timeout)
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read pid file: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("parse pid %q: %v", data, err)
	}
	return pid
}

func processAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

func waitProcessGone(t *testing.T, pid int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("process %d still alive after %s", pid, timeout)
}

func TestSupervisorLoadingToReady(t *testing.T) {
	t.Setenv("FAKE_LLAMA_MODE", "slowready")
	s := newTestSupervisor()

	if err := s.Start(context.Background(), "/tmp/fake.gguf", "tiny", 2, 2048); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if got := s.State(); got != StateLoading {
		t.Fatalf("state immediately after Start = %s, want loading", got)
	}

	waitState(t, s, StateReady, 15*time.Second)
	base := s.BaseURL()
	if !strings.HasPrefix(base, "http://127.0.0.1:") {
		t.Fatalf("BaseURL = %q, want http://127.0.0.1:<port>", base)
	}
	resp, err := http.Get(base + "/health")
	if err != nil {
		t.Fatalf("GET %s/health: %v", base, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d, want 200", resp.StatusCode)
	}

	s.Stop(2 * time.Second)
	if got := s.State(); got != StateStopped {
		t.Errorf("state after Stop = %s, want stopped", got)
	}
}

func TestSupervisorRestartsAfterCrash(t *testing.T) {
	dir := t.TempDir()
	countFile := filepath.Join(dir, "starts")
	markerFile := filepath.Join(dir, "crashed")
	t.Setenv("FAKE_LLAMA_MODE", "crash-once")
	t.Setenv("FAKE_LLAMA_COUNT_FILE", countFile)
	t.Setenv("FAKE_LLAMA_MARKER_FILE", markerFile)

	s := newTestSupervisor()
	if err := s.Start(context.Background(), "/tmp/fake.gguf", "tiny", 2, 2048); err != nil {
		t.Fatalf("Start: %v", err)
	}

	waitStartCount(t, countFile, 2, 15*time.Second)
	waitState(t, s, StateReady, 15*time.Second)

	if got := startCount(t, countFile); got < 2 {
		t.Errorf("start count = %d, want >= 2 after a crash", got)
	}
	if len(s.BaseURL()) == 0 {
		t.Error("BaseURL is empty after restart")
	}

	// The restarted process must have a different PID.
	data, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatalf("read count file: %v", err)
	}
	pids := strings.Fields(string(data))
	if len(pids) < 2 || pids[0] == pids[1] {
		t.Errorf("pids = %v, want two different pids", pids)
	}

	s.Stop(2 * time.Second)
}

func TestSupervisorFailsAfterThreeCrashes(t *testing.T) {
	countFile := filepath.Join(t.TempDir(), "starts")
	t.Setenv("FAKE_LLAMA_MODE", "crash")
	t.Setenv("FAKE_LLAMA_COUNT_FILE", countFile)

	s := newTestSupervisor()
	s.restartDelay = 20 * time.Millisecond
	if err := s.Start(context.Background(), "/tmp/fake.gguf", "tiny", 2, 2048); err != nil {
		t.Fatalf("Start: %v", err)
	}

	waitStartCount(t, countFile, maxCrashes, 15*time.Second)
	waitState(t, s, StateFailed, 10*time.Second)
	if got := startCount(t, countFile); got != maxCrashes {
		t.Errorf("start count = %d, want %d", got, maxCrashes)
	}
	s.Stop(time.Second)
	if got := s.State(); got != StateStopped {
		t.Errorf("state after Stop = %s, want stopped", got)
	}
}

func TestSupervisorStopLeavesNoProcess(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	t.Setenv("FAKE_LLAMA_MODE", "ready")
	t.Setenv("FAKE_LLAMA_PID_FILE", pidFile)

	s := newTestSupervisor()
	if err := s.Start(context.Background(), "/tmp/fake.gguf", "tiny", 2, 2048); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, s, StateReady, 15*time.Second)

	pid := readPID(t, pidFile)
	if !processAlive(pid) {
		t.Fatalf("llama-server pid %d is not alive before Stop", pid)
	}

	s.Stop(2 * time.Second)
	waitProcessGone(t, pid, 10*time.Second)
	if got := s.State(); got != StateStopped {
		t.Errorf("state after Stop = %s, want stopped", got)
	}
}

func TestSupervisorContextCancelStopsProcess(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	t.Setenv("FAKE_LLAMA_MODE", "ready")
	t.Setenv("FAKE_LLAMA_PID_FILE", pidFile)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s := newTestSupervisor()
	if err := s.Start(ctx, "/tmp/fake.gguf", "tiny", 2, 2048); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, s, StateReady, 15*time.Second)

	pid := readPID(t, pidFile)
	cancel()

	waitState(t, s, StateStopped, 15*time.Second)
	waitProcessGone(t, pid, 10*time.Second)
	s.Stop(time.Second)
}

func TestSupervisorStartValidation(t *testing.T) {
	s := newTestSupervisor()
	if err := s.Start(context.Background(), "", "tiny", 1, 1); err == nil {
		t.Error("Start accepted an empty model path")
	}
	if err := s.Start(context.Background(), "/tmp/x.gguf", "tiny", 0, 1); err == nil {
		t.Error("Start accepted zero threads")
	}
	if err := s.Start(context.Background(), "/tmp/x.gguf", "tiny", 1, 0); err == nil {
		t.Error("Start accepted zero context size")
	}
}

func TestFreePort(t *testing.T) {
	port, err := freePort()
	if err != nil {
		t.Fatalf("freePort: %v", err)
	}
	if port <= 0 {
		t.Fatalf("freePort = %d, want > 0", port)
	}
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatalf("listen on returned port %d: %v", port, err)
	}
	l.Close()
}
