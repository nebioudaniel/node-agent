package agent

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"

	"node-agent/internal/api"
	"node-agent/internal/coordinator"
	"node-agent/internal/coordinator/registry"
	"node-agent/internal/coordinator/store"
)

func TestCommandURL(t *testing.T) {
	tests := []struct {
		base, id, want string
	}{
		{"http://127.0.0.1:9090", "wrk_1", "ws://127.0.0.1:9090/v1/workers/wrk_1/connect"},
		{"https://coordinator.example", "wrk_2", "wss://coordinator.example/v1/workers/wrk_2/connect"},
		{"http://127.0.0.1:9090/prefix", "wrk_3", "ws://127.0.0.1:9090/prefix/v1/workers/wrk_3/connect"},
	}
	for _, tc := range tests {
		got, err := commandURL(tc.base, tc.id)
		if err != nil {
			t.Fatalf("commandURL(%q): %v", tc.base, err)
		}
		if got != tc.want {
			t.Errorf("commandURL(%q) = %q, want %q", tc.base, got, tc.want)
		}
	}

	if _, err := commandURL("ftp://x", "wrk_1"); err == nil {
		t.Error("commandURL accepted an unsupported scheme")
	}
}

func waitUntil(t *testing.T, timeout time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func startCoordinator(t *testing.T, reg *registry.Registry, gw *coordinator.Gateway, ln net.Listener) *http.Server {
	t.Helper()
	models := coordinator.NewModelService(store.NewMemoryModelStore(), t.TempDir())
	h := coordinator.NewHandlerWithGateway(reg, coordinator.NewTokenStore(nil), coordinator.NewMemoryUserStore(), coordinator.NewMemorySessionStore(), models, gw)
	srv := &http.Server{Handler: h}
	go func() {
		_ = srv.Serve(ln)
	}()
	return srv
}

// TestRunCommandsReconnectsAfterCoordinatorRestart exercises the real agent
// connection loop against the real coordinator handler. The coordinator is
// stopped and a new one is started on the same address; the agent must
// reconnect and answer a second ping on the new gateway.
func TestRunCommandsReconnectsAfterCoordinatorRestart(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	reg := registry.New(nil)
	id := "wrk_reconnect_test"
	secret := "reconnect-secret"
	if err := reg.Register(id, "reconnect-host", "test", "test", "test-cpu", 4, 8_000_000_000, nil, registry.HashSecret(secret)); err != nil {
		t.Fatalf("register worker: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	base := "http://" + addr

	gw1 := coordinator.NewGateway(logger)
	srv1 := startCoordinator(t, reg, gw1, ln)
	t.Cleanup(func() {
		gw1.CloseAll()
		srv1.Close()
	})

	dir := t.TempDir()
	if err := SaveIdentity(dir, Identity{WorkerID: id, Secret: secret}); err != nil {
		t.Fatalf("save identity: %v", err)
	}

	client := NewClient(base, dir, logger)
	handler := NewCommandHandler(base, logger)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		client.RunCommands(ctx, handler)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("RunCommands did not stop after cancellation")
		}
	})

	waitUntil(t, 5*time.Second, "first connection", func() bool { return gw1.Connected(id) })
	if err := gw1.Send(id, api.Envelope{Type: api.MessagePing}); err != nil {
		t.Fatalf("send ping to first coordinator: %v", err)
	}
	waitUntil(t, 5*time.Second, "first pong", func() bool { return !gw1.LastPong(id).IsZero() })

	// Restart: close the gateway connections, then the HTTP server and its
	// listener. A fresh gateway/server pair binds the same address.
	gw1.CloseAll()
	if err := srv1.Close(); err != nil {
		t.Fatalf("close first server: %v", err)
	}

	var ln2 net.Listener
	deadline := time.Now().Add(5 * time.Second)
	for {
		ln2, err = net.Listen("tcp", addr)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("rebind %s: %v", addr, err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	gw2 := coordinator.NewGateway(logger)
	srv2 := startCoordinator(t, reg, gw2, ln2)
	t.Cleanup(func() {
		gw2.CloseAll()
		srv2.Close()
	})

	waitUntil(t, 10*time.Second, "reconnect to restarted coordinator", func() bool {
		return gw2.Connected(id)
	})
	if err := gw2.Send(id, api.Envelope{Type: api.MessagePing}); err != nil {
		t.Fatalf("send ping to restarted coordinator: %v", err)
	}
	waitUntil(t, 5*time.Second, "pong after restart", func() bool { return !gw2.LastPong(id).IsZero() })
}
