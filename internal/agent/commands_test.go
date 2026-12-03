package agent

import (
	"context"
	"strings"
	"sync"
	"testing"

	"node-agent/internal/api"
)

type captureSender struct {
	mu   sync.Mutex
	envs []api.Envelope
}

func (c *captureSender) send(env api.Envelope) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.envs = append(c.envs, env)
	return nil
}

func (c *captureSender) all() []api.Envelope {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]api.Envelope, len(c.envs))
	copy(out, c.envs)
	return out
}

func TestCommandHandlerPingRepliesPong(t *testing.T) {
	h := NewCommandHandler("http://127.0.0.1:9090", nil)
	sender := &captureSender{}
	h.SetSender(sender.send)

	h.Handle(context.Background(), api.Envelope{Type: api.MessagePing})

	envs := sender.all()
	if len(envs) != 1 {
		t.Fatalf("sent %d replies, want 1", len(envs))
	}
	if envs[0].Type != api.MessagePong {
		t.Fatalf("reply type = %q, want %q", envs[0].Type, api.MessagePong)
	}
}

func TestCommandHandlerUnknownTypeIsIgnored(t *testing.T) {
	h := NewCommandHandler("http://127.0.0.1:9090", nil)
	sender := &captureSender{}
	h.SetSender(sender.send)

	// Must not panic and must not send anything.
	h.Handle(context.Background(), api.Envelope{Type: "exec"})
	h.Handle(context.Background(), api.Envelope{Type: "totally_unknown"})

	if got := len(sender.all()); got != 0 {
		t.Fatalf("unknown commands produced %d replies, want 0", got)
	}

	// The handler must still work afterwards.
	h.Handle(context.Background(), api.Envelope{Type: api.MessagePing})
	envs := sender.all()
	if len(envs) != 1 || envs[0].Type != api.MessagePong {
		t.Fatalf("after unknown commands, replies = %+v, want one pong", envs)
	}
}

func TestCommandHandlerRejectsBadLoadModel(t *testing.T) {
	h := NewCommandHandler("http://127.0.0.1:9090", nil)
	sender := &captureSender{}
	h.SetSender(sender.send)

	h.Handle(context.Background(), api.Envelope{
		Type: api.MessageLoadModel,
		LoadModel: &api.LoadModel{
			Name:   "tiny",
			URL:    "http://evil.example/v1/models/tiny/download",
			SHA256: strings.Repeat("a", 64),
			Size:   10,
		},
	})

	envs := sender.all()
	if len(envs) != 1 {
		t.Fatalf("sent %d replies, want 1", len(envs))
	}
	state := envs[0].ModelState
	if envs[0].Type != api.MessageModelState || state == nil {
		t.Fatalf("reply = %+v, want model_state", envs[0])
	}
	if state.State != api.ModelStateFailed {
		t.Errorf("state = %q, want %q", state.State, api.ModelStateFailed)
	}
	if !strings.Contains(state.Error, "does not point at the configured coordinator") {
		t.Errorf("error = %q, want a coordinator mismatch message", state.Error)
	}
}

func TestValidateLoadModel(t *testing.T) {
	h := NewCommandHandler("http://127.0.0.1:9090", nil)
	valid := api.LoadModel{
		Name:   "qwen2.5-1.5b",
		URL:    "http://127.0.0.1:9090/v1/models/qwen2.5-1.5b/download",
		SHA256: strings.Repeat("ab", 32),
		Size:   1000,
	}

	tests := []struct {
		name    string
		msg     *api.LoadModel
		wantErr string
	}{
		{"valid", &valid, ""},
		{"nil payload", nil, "payload is missing"},
		{"empty name", &api.LoadModel{Name: "", URL: valid.URL, SHA256: valid.SHA256}, "invalid model name"},
		{"traversal name", &api.LoadModel{Name: "../x", URL: valid.URL, SHA256: valid.SHA256}, "invalid model name"},
		{"slash name", &api.LoadModel{Name: "a/b", URL: valid.URL, SHA256: valid.SHA256}, "invalid model name"},
		{"negative size", &api.LoadModel{Name: valid.Name, URL: valid.URL, SHA256: valid.SHA256, Size: -1}, "invalid size"},
		{"short sha", &api.LoadModel{Name: valid.Name, URL: valid.URL, SHA256: "abc", Size: 1}, "invalid sha256"},
		{"non-hex sha", &api.LoadModel{Name: valid.Name, URL: valid.URL, SHA256: strings.Repeat("zz", 32), Size: 1}, "invalid sha256"},
		{"wrong host", &api.LoadModel{Name: valid.Name, URL: "http://evil.example/v1/models/x/download", SHA256: valid.SHA256, Size: 1}, "does not point at the configured coordinator"},
		{"wrong port", &api.LoadModel{Name: valid.Name, URL: "http://127.0.0.1:9999/v1/models/x/download", SHA256: valid.SHA256, Size: 1}, "does not point at the configured coordinator"},
		{"wrong path", &api.LoadModel{Name: valid.Name, URL: "http://127.0.0.1:9090/v1/workers", SHA256: valid.SHA256, Size: 1}, "not a model download path"},
		{"bad scheme", &api.LoadModel{Name: valid.Name, URL: "ftp://127.0.0.1:9090/v1/models/x/download", SHA256: valid.SHA256, Size: 1}, "scheme must be http or https"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.validateLoadModel(tc.msg)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("validateLoadModel: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("validateLoadModel accepted an invalid message")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %q, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}

func TestValidModelName(t *testing.T) {
	for _, name := range []string{"tiny", "qwen2.5-1.5b-instruct-q4_k_m", "A_B-9"} {
		if !validModelName(name) {
			t.Errorf("validModelName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"", ".", "..", "../x", "a/b", `a\b`, "a b", "a..b", "a;b"} {
		if validModelName(name) {
			t.Errorf("validModelName(%q) = true, want false", name)
		}
	}
}
