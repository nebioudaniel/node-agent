package agent

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"node-agent/internal/agent/runtime"
	"node-agent/internal/api"
)

// ModelStore obtains and verifies a model file. *runtime.Store implements it;
// tests substitute a fake so no download happens.
type ModelStore interface {
	EnsureURL(ctx context.Context, m runtime.ModelInfo, rawURL string) (string, error)
}

// Supervisor owns the llama-server process. *runtime.Supervisor implements it;
// tests substitute a fake so no binary is needed.
type Supervisor interface {
	Start(ctx context.Context, modelPath, name string, threads, ctxSize int) error
	Stop(timeout time.Duration)
	State() runtime.State
	LoadedModels() []string
	Model() string
	BaseURL() string
}

const (
	defaultModelContext = 4096
	modelLoadPoll       = 100 * time.Millisecond
	modelLoadTimeout    = 15 * time.Minute
	modelStopGrace      = 5 * time.Second
)

// CommandHandler executes coordinator commands received over the WebSocket.
// The switch in Handle is deliberately fixed: a coordinator can never ask an
// agent to run an arbitrary command.
type CommandHandler struct {
	base *url.URL
	log  *slog.Logger

	mu     sync.RWMutex
	sender func(api.Envelope) error

	store      ModelStore
	supervisor Supervisor
	threads    int
	ctxSize    int

	// opMu/busy serialise model operations. A download and a llama-server start
	// can take minutes, so Handle returns immediately instead of blocking the
	// read loop that has to answer pings.
	opMu sync.Mutex
	busy bool

	// taskCancels lets a cancel_task command stop a streaming llama-server
	// request. One task runs per connection slot; the map is keyed by task id.
	taskMu      sync.Mutex
	taskCancels map[string]context.CancelFunc
}

// NewCommandHandler builds a handler for an agent talking to coordinatorBase.
// The sender is installed by the connection loop on every (re)connect. A model
// runtime is installed separately with SetModelRuntime.
func NewCommandHandler(coordinatorBase string, log *slog.Logger) *CommandHandler {
	if log == nil {
		log = slog.Default()
	}
	base, err := url.Parse(coordinatorBase)
	if err != nil || base.Scheme == "" || base.Host == "" {
		log.Error("invalid coordinator URL; command validation will reject load_model", "url", coordinatorBase, "err", err)
		base = nil
	}
	threads := goruntime.NumCPU()
	if threads <= 0 {
		threads = 1
	}
	return &CommandHandler{
		base:        base,
		log:         log,
		threads:     threads,
		ctxSize:     defaultModelContext,
		taskCancels: make(map[string]context.CancelFunc),
	}
}

// SetModelRuntime installs the download store and the llama-server supervisor.
// A handler without a runtime still validates commands but reports that model
// loading is unavailable.
func (h *CommandHandler) SetModelRuntime(store ModelStore, supervisor Supervisor) {
	h.store = store
	h.supervisor = supervisor
}

// SetSender installs the function used to send replies. Passing nil disables
// replies (used when the connection is closing).
func (h *CommandHandler) SetSender(send func(api.Envelope) error) {
	h.mu.Lock()
	h.sender = send
	h.mu.Unlock()
}

// Handle runs one command. Unknown types are logged and ignored so a newer
// coordinator cannot crash an older agent.
func (h *CommandHandler) Handle(ctx context.Context, env api.Envelope) {
	switch env.Type {
	case api.MessagePing:
		h.reply(api.Envelope{Type: api.MessagePong})

	case api.MessageDrain:
		h.log.Warn("coordinator asked agent to drain; no new work should be accepted")

	case api.MessageGoingAway:
		h.log.Info("coordinator is going away; command channel will reconnect")

	case api.MessageLoadModel:
		msg, err := h.validateLoadModel(env.LoadModel)
		if err != nil {
			name := ""
			if env.LoadModel != nil {
				name = env.LoadModel.Name
			}
			h.log.Warn("rejected load_model", "model", name, "err", err)
			h.replyModelState(name, api.ModelStateFailed, err.Error())
			return
		}
		h.handleLoad(ctx, msg)

	case api.MessageUnloadModel:
		msg, err := h.validateUnloadModel(env.UnloadModel)
		if err != nil {
			name := ""
			if env.UnloadModel != nil {
				name = env.UnloadModel.Name
			}
			h.log.Warn("rejected unload_model", "model", name, "err", err)
			h.replyModelState(name, api.ModelStateFailed, err.Error())
			return
		}
		h.handleUnload(msg)

	case api.MessageRunTask:
		if env.RunTask == nil || env.RunTask.TaskID == "" || env.RunTask.Model == "" || len(env.RunTask.Messages) == 0 {
			h.log.Warn("rejected run_task", "err", "missing task id, model or messages")
			h.replyTaskError(idOf(env.RunTask), "invalid run_task")
			return
		}
		h.handleRunTask(ctx, *env.RunTask)

	case api.MessageCancelTask:
		if env.CancelTask != nil {
			h.cancelTask(env.CancelTask.TaskID)
		}

	default:
		h.log.Warn("unknown command type ignored", "type", env.Type)
	}
}

// handleLoad validates, then runs the download and start in the background so
// the command read loop stays free to answer pings and accept unloads.
func (h *CommandHandler) handleLoad(ctx context.Context, msg api.LoadModel) {
	if h.store == nil || h.supervisor == nil {
		h.replyModelState(msg.Name, api.ModelStateFailed, "model runtime is not configured")
		return
	}

	h.opMu.Lock()
	if h.busy {
		h.opMu.Unlock()
		h.replyModelState(msg.Name, api.ModelStateFailed, "another model operation is in progress")
		return
	}
	h.busy = true
	h.opMu.Unlock()

	go h.runLoad(ctx, msg)
}

func (h *CommandHandler) runLoad(ctx context.Context, msg api.LoadModel) {
	defer h.finishOp()

	// A repeated load for the model that is already serving is a no-op. This
	// also means a second load command never re-downloads the file.
	if h.supervisor.State() == runtime.StateReady && hasModel(h.supervisor.LoadedModels(), msg.Name) {
		h.log.Info("model already loaded", "model", msg.Name)
		h.replyModelState(msg.Name, api.ModelStateReady, "")
		return
	}

	h.replyModelState(msg.Name, api.ModelStateLoading, "")

	info := runtime.ModelInfo{
		Name:      msg.Name,
		File:      modelFileName(msg.Name),
		SHA256:    msg.SHA256,
		SizeBytes: msg.Size,
	}
	path, err := h.store.EnsureURL(ctx, info, msg.URL)
	if err != nil {
		h.log.Warn("model download failed", "model", msg.Name, "err", err)
		h.replyModelState(msg.Name, api.ModelStateFailed, err.Error())
		return
	}

	// Switching models: stop the current process before starting another. The
	// download above already finished, so the old model served traffic while
	// the new file arrived.
	if state := h.supervisor.State(); state == runtime.StateReady || state == runtime.StateLoading {
		h.log.Info("stopping current model before loading a new one", "model", msg.Name)
		h.supervisor.Stop(modelStopGrace)
	}

	if err := h.supervisor.Start(ctx, path, msg.Name, h.threads, h.ctxSize); err != nil {
		h.log.Warn("start llama-server failed", "model", msg.Name, "err", err)
		h.replyModelState(msg.Name, api.ModelStateFailed, err.Error())
		return
	}

	if err := h.waitReady(ctx); err != nil {
		h.log.Warn("model did not become ready", "model", msg.Name, "err", err)
		h.replyModelState(msg.Name, api.ModelStateFailed, err.Error())
		return
	}

	h.log.Info("model ready", "model", msg.Name)
	h.replyModelState(msg.Name, api.ModelStateReady, "")
}

// waitReady polls the supervisor until llama-server is ready or failed. Polling
// keeps the command handler free of a supervisor-specific notification API and
// is cheap relative to a model load.
func (h *CommandHandler) waitReady(ctx context.Context) error {
	deadline := time.NewTimer(modelLoadTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(modelLoadPoll)
	defer ticker.Stop()

	for {
		switch h.supervisor.State() {
		case runtime.StateReady:
			return nil
		case runtime.StateFailed:
			return errors.New("llama-server failed to load the model")
		case runtime.StateStopped:
			return errors.New("llama-server stopped before the model became ready")
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("timed out waiting for the model to become ready")
		case <-ticker.C:
		}
	}
}

func hasModel(models []string, name string) bool {
	for _, m := range models {
		if m == name {
			return true
		}
	}
	return false
}

func (h *CommandHandler) finishOp() {
	h.opMu.Lock()
	h.busy = false
	h.opMu.Unlock()
}

// modelFileName derives a safe local file name from a validated model name. The
// command message has no file field, so the agent keeps its own convention.
func modelFileName(name string) string {
	if strings.HasSuffix(strings.ToLower(name), ".gguf") {
		return name
	}
	return name + ".gguf"
}

// handleUnload stops llama-server in the background and reports unloaded.
func (h *CommandHandler) handleUnload(msg api.UnloadModel) {
	if h.supervisor == nil {
		h.replyModelState(msg.Name, api.ModelStateFailed, "model runtime is not configured")
		return
	}

	h.opMu.Lock()
	if h.busy {
		h.opMu.Unlock()
		h.replyModelState(msg.Name, api.ModelStateFailed, "another model operation is in progress")
		return
	}
	h.busy = true
	h.opMu.Unlock()

	go func() {
		defer h.finishOp()
		h.log.Info("unload_model received", "model", msg.Name)
		h.supervisor.Stop(modelStopGrace)
		h.replyModelState(msg.Name, api.ModelStateUnloaded, "")
	}()
}

// ReportCurrentState re-sends the supervisor's state after a reconnect so the
// coordinator does not keep showing "loading" for a model that finished while
// the command channel was down.
func (h *CommandHandler) ReportCurrentState() {
	if h.supervisor == nil {
		return
	}
	name := h.supervisor.Model()
	if name == "" {
		return
	}

	var state string
	switch h.supervisor.State() {
	case runtime.StateLoading:
		state = api.ModelStateLoading
	case runtime.StateReady:
		state = api.ModelStateReady
	case runtime.StateFailed:
		state = api.ModelStateFailed
	default:
		return
	}
	h.replyModelState(name, state, "")
}

func (h *CommandHandler) reply(env api.Envelope) {
	h.mu.RLock()
	send := h.sender
	h.mu.RUnlock()
	if send == nil {
		h.log.Warn("no command channel for reply", "type", env.Type)
		return
	}
	if err := send(env); err != nil {
		h.log.Warn("send command reply failed", "type", env.Type, "err", err)
	}
}

func (h *CommandHandler) replyModelState(name, state, errText string) {
	h.reply(api.Envelope{
		Type: api.MessageModelState,
		ModelState: &api.ModelState{
			Name:  name,
			State: state,
			Error: errText,
		},
	})
}

// validateLoadModel checks every field before the agent touches the network or
// the filesystem. The URL must point at the configured coordinator; a command
// can never redirect the agent to an arbitrary host.
func (h *CommandHandler) validateLoadModel(msg *api.LoadModel) (api.LoadModel, error) {
	if msg == nil {
		return api.LoadModel{}, errors.New("load_model payload is missing")
	}
	if !validModelName(msg.Name) {
		return api.LoadModel{}, fmt.Errorf("invalid model name %q", msg.Name)
	}
	if msg.Size < 0 {
		return api.LoadModel{}, fmt.Errorf("invalid size %d: must be >= 0", msg.Size)
	}
	if len(msg.SHA256) != 64 {
		return api.LoadModel{}, fmt.Errorf("invalid sha256 %q: must be 64 hex characters", msg.SHA256)
	}
	if _, err := hex.DecodeString(msg.SHA256); err != nil {
		return api.LoadModel{}, fmt.Errorf("invalid sha256 %q: %w", msg.SHA256, err)
	}

	u, err := url.Parse(msg.URL)
	if err != nil {
		return api.LoadModel{}, fmt.Errorf("invalid url %q: %w", msg.URL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return api.LoadModel{}, fmt.Errorf("invalid url %q: scheme must be http or https", msg.URL)
	}
	if u.Host == "" {
		return api.LoadModel{}, fmt.Errorf("invalid url %q: host is empty", msg.URL)
	}
	if h.base == nil {
		return api.LoadModel{}, errors.New("agent has no valid coordinator URL to compare against")
	}
	if !strings.EqualFold(u.Scheme, h.base.Scheme) || !strings.EqualFold(u.Host, h.base.Host) {
		return api.LoadModel{}, fmt.Errorf("url %q does not point at the configured coordinator %s://%s", msg.URL, h.base.Scheme, h.base.Host)
	}
	if !strings.HasPrefix(u.Path, "/v1/models/") {
		return api.LoadModel{}, fmt.Errorf("url %q is not a model download path", msg.URL)
	}

	return *msg, nil
}

func (h *CommandHandler) validateUnloadModel(msg *api.UnloadModel) (api.UnloadModel, error) {
	if msg == nil {
		return api.UnloadModel{}, errors.New("unload_model payload is missing")
	}
	if !validModelName(msg.Name) {
		return api.UnloadModel{}, fmt.Errorf("invalid model name %q", msg.Name)
	}
	return *msg, nil
}

// validModelName accepts a bare, shell-safe model identifier. It never accepts
// path separators, "..", or characters that could confuse a filename.
func validModelName(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	if name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '.', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}
