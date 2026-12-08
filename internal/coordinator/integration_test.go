package coordinator

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"node-agent/internal/agent"
	"node-agent/internal/coordinator/registry"
	"node-agent/internal/specs"
)

// poll retries ok every 20ms until it returns true or timeout elapses. It
// fails the test on timeout. Tests use this instead of time.Sleep so they wait
// exactly as long as the system needs and fail with a clear message.
func poll(t *testing.T, timeout time.Duration, ok func() bool) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	for {
		if ok() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("condition not met within %s", timeout)
		}
		<-ticker.C
	}
}

// byHostname indexes the registry list by hostname. The integration test gives
// each agent a distinct hostname so it can identify workers without touching
// agent.Client's unexported identity field.
func byHostname(workers []*registry.View) map[string]*registry.View {
	out := make(map[string]*registry.View, len(workers))
	for _, w := range workers {
		out[w.Hostname] = w
	}
	return out
}

// TestThreeAgentHeartbeatIntegration exercises the real agent.Client against
// the real coordinator handler over HTTP. It uses a shared fake clock so the
// test can jump forward 50 seconds instantly.
func TestThreeAgentHeartbeatIntegration(t *testing.T) {
	clock := newFakeClock()

	reg := registry.New(clock.Now)
	tokens := NewTokenStore(clock.Now)
	plain, err := tokens.Create(time.Hour, 3, map[string]string{"pool": "integration"})
	if err != nil {
		t.Fatalf("create join token: %v", err)
	}

	srv := httptest.NewServer(NewHandler(reg, tokens, NewMemoryUserStore(), NewMemorySessionStore()))

	hostnames := []string{"agent-a", "agent-b", "agent-c"}
	clients := make([]*agent.Client, len(hostnames))
	contexts := make([]context.Context, len(hostnames))
	cancels := make([]context.CancelFunc, len(hostnames))
	for i := range hostnames {
		clients[i] = agent.NewClient(srv.URL, t.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil)))
		clients[i].SetHeartbeatInterval(50 * time.Millisecond)
		contexts[i], cancels[i] = context.WithCancel(context.Background())
	}

	var wg sync.WaitGroup
	done := make([]chan struct{}, len(clients))
	wg.Add(len(clients))
	for i := range clients {
		i := i
		done[i] = make(chan struct{})
		go func() {
			defer wg.Done()
			defer close(done[i])
			clients[i].Run(contexts[i], plain, specs.Specs{
				Hostname: hostnames[i],
				OS:       "test",
				Arch:     "test",
				CPU:      "Test CPU",
				Cores:    1,
				TotalRAM: 8_000_000_000,
			})
		}()
	}
	t.Cleanup(func() {
		for _, cancel := range cancels {
			cancel()
		}
		wg.Wait()
		srv.Close()
	})

	// Wait until all three agents have registered and heartbeated once.
	poll(t, 5*time.Second, func() bool {
		workers := byHostname(reg.List())
		for _, hostname := range hostnames {
			w := workers[hostname]
			if w == nil || w.Status != "online" {
				return false
			}
		}
		return true
	})

	before := byHostname(reg.List())
	idsBefore := map[string]string{
		"agent-a": before["agent-a"].ID,
		"agent-b": before["agent-b"].ID,
		"agent-c": before["agent-c"].ID,
	}
	lastA := before["agent-a"].LastSeen
	lastC := before["agent-c"].LastSeen

	// Stop only agent-b, and wait for Run to return before moving the clock so
	// no in-flight request from it can stamp the new time.
	cancels[1]()
	select {
	case <-done[1]:
	case <-time.After(time.Second):
		t.Fatal("agent-b did not stop after context cancellation")
	}

	// Jump past OfflineAfter (45s). agent-b is frozen at the old LastSeen;
	// agents a and c must heartbeat again at the new time.
	clock.Advance(50 * time.Second)

	poll(t, 5*time.Second, func() bool {
		workers := byHostname(reg.List())
		a, c := workers["agent-a"], workers["agent-c"]
		return a != nil && c != nil &&
			a.Status == "online" && c.Status == "online" &&
			a.LastSeen.After(lastA) && c.LastSeen.After(lastC)
	})

	after := byHostname(reg.List())
	for _, hostname := range []string{"agent-a", "agent-c"} {
		w := after[hostname]
		if w == nil {
			t.Fatalf("%s missing from list", hostname)
		}
		if w.Status != "online" {
			t.Errorf("%s status = %q, want online", hostname, w.Status)
		}
		if w.ID != idsBefore[hostname] {
			t.Errorf("%s id changed from %q to %q (re-registered)", hostname, idsBefore[hostname], w.ID)
		}
	}
	if w := after["agent-b"]; w == nil {
		t.Fatal("agent-b missing from list")
	} else {
		if w.Status != "offline" {
			t.Errorf("agent-b status = %q, want offline", w.Status)
		}
		if w.ID != idsBefore["agent-b"] {
			t.Errorf("agent-b id changed from %q to %q", idsBefore["agent-b"], w.ID)
		}
	}
}
