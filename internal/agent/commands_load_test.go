package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"node-agent/internal/agent/runtime"
	"node-agent/internal/api"
)

type fakeModelStore struct {
	mu    sync.Mutex
	calls int
	info  runtime.ModelInfo
	url   string
	err   error
	path  string
}

func (f *fakeModelStore) EnsureURL(_ context.Context, m runtime.ModelInfo, rawURL string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.info = m
	f.url = rawURL
	if f.err != nil {
		return "", f.err
	}
	if f.path != "" {
		return f.path, nil
	}
	return "/tmp/" + m.File, nil
}

func (f *fakeModelStore) snapshot() (int, runtime.ModelInfo, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.info, f.url
}

type fakeSupervisor struct {
	mu      sync.Mutex
	state   runtime.State
	model   string
	starts  int
	path    string
	name    string
	err     error
	baseURL string
}

func (f *fakeSupervisor) Start(_ context.Context, modelPath, name string, _ int, _ int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		f.state = runtime.StateFailed
		return f.err
	}
	f.starts++
	f.path = modelPath
	f.name = name
	f.model = name
	f.state = runtime.StateReady
	return nil
}

func (f *fakeSupervisor) Stop(time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state = runtime.StateStopped
	f.model = ""
}

func (f *fakeSupervisor) State() runtime.State {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

func (f *fakeSupervisor) LoadedModels() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.state == runtime.StateReady && f.model != "" {
		return []string{f.model}
	}
	return nil
}

func (f *fakeSupervisor) Model() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.model
}

func (f *fakeSupervisor) BaseURL() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.baseURL
}

func (f *fakeSupervisor) snapshot() (int, string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts, f.path, f.name
}

func waitIdle(t *testing.T, h *CommandHandler) {
	t.Helper()
	waitUntil(t, 2*time.Second, "command handler to become idle", func() bool {
		h.opMu.Lock()
		defer h.opMu.Unlock()
		return !h.busy
	})
}

func loadEnvelope(name string) api.Envelope {
	return api.Envelope{
		Type: api.MessageLoadModel,
		LoadModel: &api.LoadModel{
			Name:   name,
			URL:    "http://127.0.0.1:9090/v1/models/" + name + "/download",
			SHA256: strings.Repeat("ab", 32),
			Size:   1234,
		},
	}
}

func TestCommandHandlerLoadModelFlow(t *testing.T) {
	h := NewCommandHandler("http://127.0.0.1:9090", nil)
	st := &fakeModelStore{}
	sup := &fakeSupervisor{state: runtime.StateStopped}
	h.SetModelRuntime(st, sup)

	sender := &captureSender{}
	h.SetSender(sender.send)

	h.Handle(context.Background(), loadEnvelope("tiny"))

	waitUntil(t, 2*time.Second, "loading and ready states", func() bool {
		return len(sender.all()) >= 2
	})
	envs := sender.all()
	if envs[0].ModelState == nil || envs[0].ModelState.State != api.ModelStateLoading {
		t.Fatalf("first report = %+v, want loading", envs[0].ModelState)
	}
	last := envs[len(envs)-1]
	if last.ModelState == nil || last.ModelState.State != api.ModelStateReady {
		t.Fatalf("last report = %+v, want ready", last.ModelState)
	}
	if last.ModelState.Name != "tiny" {
		t.Errorf("reported name = %q, want tiny", last.ModelState.Name)
	}

	calls, info, rawURL := st.snapshot()
	if calls != 1 {
		t.Errorf("EnsureURL calls = %d, want 1", calls)
	}
	if info.File != "tiny.gguf" {
		t.Errorf("local file = %q, want tiny.gguf", info.File)
	}
	if info.SHA256 != strings.Repeat("ab", 32) || info.SizeBytes != 1234 {
		t.Errorf("model info = %+v, want the command's checksum and size", info)
	}
	if rawURL != "http://127.0.0.1:9090/v1/models/tiny/download" {
		t.Errorf("download URL = %q, want the command URL", rawURL)
	}

	starts, path, name := sup.snapshot()
	if starts != 1 || path != "/tmp/tiny.gguf" || name != "tiny" {
		t.Errorf("Start = (%d, %q, %q), want (1, /tmp/tiny.gguf, tiny)", starts, path, name)
	}
}

func TestCommandHandlerLoadModelDownloadFailure(t *testing.T) {
	h := NewCommandHandler("http://127.0.0.1:9090", nil)
	st := &fakeModelStore{err: errors.New("coordinator unavailable")}
	sup := &fakeSupervisor{state: runtime.StateStopped}
	h.SetModelRuntime(st, sup)

	sender := &captureSender{}
	h.SetSender(sender.send)

	h.Handle(context.Background(), loadEnvelope("tiny"))
	waitUntil(t, 2*time.Second, "failed state", func() bool {
		envs := sender.all()
		return len(envs) >= 2 && envs[len(envs)-1].ModelState != nil
	})

	last := sender.all()[len(sender.all())-1]
	if last.ModelState.State != api.ModelStateFailed {
		t.Errorf("state = %q, want failed", last.ModelState.State)
	}
	if !strings.Contains(last.ModelState.Error, "coordinator unavailable") {
		t.Errorf("error = %q, want the download error", last.ModelState.Error)
	}
	if starts, _, _ := sup.snapshot(); starts != 0 {
		t.Errorf("supervisor started %d times after a failed download, want 0", starts)
	}
}

func TestCommandHandlerSecondLoadSkipsDownload(t *testing.T) {
	h := NewCommandHandler("http://127.0.0.1:9090", nil)
	st := &fakeModelStore{}
	sup := &fakeSupervisor{state: runtime.StateStopped}
	h.SetModelRuntime(st, sup)

	sender := &captureSender{}
	h.SetSender(sender.send)

	h.Handle(context.Background(), loadEnvelope("tiny"))
	waitUntil(t, 2*time.Second, "first load ready", func() bool {
		envs := sender.all()
		return len(envs) == 2 && envs[1].ModelState != nil && envs[1].ModelState.State == api.ModelStateReady
	})
	waitIdle(t, h)

	before := len(sender.all())
	h.Handle(context.Background(), loadEnvelope("tiny"))
	waitUntil(t, 2*time.Second, "second load ready", func() bool {
		envs := sender.all()
		return len(envs) > before && envs[len(envs)-1].ModelState != nil &&
			envs[len(envs)-1].ModelState.State == api.ModelStateReady
	})
	waitIdle(t, h)

	if calls, _, _ := st.snapshot(); calls != 1 {
		t.Errorf("EnsureURL calls = %d, want 1 (second load must not download again)", calls)
	}
	if starts, _, _ := sup.snapshot(); starts != 1 {
		t.Errorf("supervisor starts = %d, want 1 (second load must not restart)", starts)
	}
}

func TestCommandHandlerLoadModelStartFailure(t *testing.T) {
	h := NewCommandHandler("http://127.0.0.1:9090", nil)
	st := &fakeModelStore{}
	sup := &fakeSupervisor{state: runtime.StateStopped, err: errors.New("llama-server missing")}
	h.SetModelRuntime(st, sup)

	sender := &captureSender{}
	h.SetSender(sender.send)

	h.Handle(context.Background(), loadEnvelope("tiny"))
	waitUntil(t, 2*time.Second, "start failure reported", func() bool {
		envs := sender.all()
		return len(envs) >= 2 && envs[len(envs)-1].ModelState != nil
	})

	last := sender.all()[len(sender.all())-1]
	if last.ModelState.State != api.ModelStateFailed {
		t.Errorf("state = %q, want failed", last.ModelState.State)
	}
	if !strings.Contains(last.ModelState.Error, "llama-server missing") {
		t.Errorf("error = %q, want the start error", last.ModelState.Error)
	}
}

func TestCommandHandlerLoadWithoutRuntime(t *testing.T) {
	h := NewCommandHandler("http://127.0.0.1:9090", nil)
	sender := &captureSender{}
	h.SetSender(sender.send)

	h.Handle(context.Background(), loadEnvelope("tiny"))

	envs := sender.all()
	if len(envs) != 1 || envs[0].ModelState == nil {
		t.Fatalf("reports = %+v, want one model_state", envs)
	}
	if envs[0].ModelState.State != api.ModelStateFailed {
		t.Errorf("state = %q, want failed", envs[0].ModelState.State)
	}
	if !strings.Contains(envs[0].ModelState.Error, "not configured") {
		t.Errorf("error = %q, want a not-configured message", envs[0].ModelState.Error)
	}
}

func TestCommandHandlerReportCurrentState(t *testing.T) {
	h := NewCommandHandler("http://127.0.0.1:9090", nil)
	sup := &fakeSupervisor{state: runtime.StateReady, model: "tiny"}
	h.SetModelRuntime(&fakeModelStore{}, sup)

	sender := &captureSender{}
	h.SetSender(sender.send)
	h.ReportCurrentState()

	envs := sender.all()
	if len(envs) != 1 || envs[0].ModelState == nil {
		t.Fatalf("reports = %+v, want one model_state", envs)
	}
	if envs[0].ModelState.Name != "tiny" || envs[0].ModelState.State != api.ModelStateReady {
		t.Errorf("report = %+v, want tiny/ready", envs[0].ModelState)
	}
}

func TestModelFileName(t *testing.T) {
	tests := map[string]string{
		"tiny":      "tiny.gguf",
		"tiny.gguf": "tiny.gguf",
		"QWEN.GGUF": "QWEN.GGUF",
	}
	for in, want := range tests {
		if got := modelFileName(in); got != want {
			t.Errorf("modelFileName(%q) = %q, want %q", in, got, want)
		}
	}
}
