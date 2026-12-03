package agent

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"

	"node-agent/internal/api"
)

// CommandHandler executes coordinator commands received over the WebSocket.
// The switch in Handle is deliberately fixed: a coordinator can never ask an
// agent to run an arbitrary command.
type CommandHandler struct {
	base *url.URL
	log  *slog.Logger

	mu     sync.RWMutex
	sender func(api.Envelope) error
}

// NewCommandHandler builds a handler for an agent talking to coordinatorBase.
// The sender is installed by the connection loop on every (re)connect.
func NewCommandHandler(coordinatorBase string, log *slog.Logger) *CommandHandler {
	if log == nil {
		log = slog.Default()
	}
	base, err := url.Parse(coordinatorBase)
	if err != nil || base.Scheme == "" || base.Host == "" {
		log.Error("invalid coordinator URL; command validation will reject load_model", "url", coordinatorBase, "err", err)
		base = nil
	}
	return &CommandHandler{base: base, log: log}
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

	default:
		h.log.Warn("unknown command type ignored", "type", env.Type)
	}
}

// handleLoad is completed in Step 3.5. Until a model runtime is wired, the
// agent reports a clear failure instead of pretending the model is loaded.
func (h *CommandHandler) handleLoad(_ context.Context, msg api.LoadModel) {
	h.log.Info("load_model received", "model", msg.Name)
	h.replyModelState(msg.Name, api.ModelStateFailed, "model runtime is not configured")
}

// handleUnload is completed in Step 3.5.
func (h *CommandHandler) handleUnload(msg api.UnloadModel) {
	h.log.Info("unload_model received", "model", msg.Name)
	h.replyModelState(msg.Name, api.ModelStateUnloaded, "")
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
