package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"node-agent/internal/api"
)

// fakeWS is a minimal wsWriter for gateway tests. It records messages and
// signals when the gateway closes it.
type fakeWS struct {
	mu       sync.Mutex
	msgs     [][]byte
	closed   bool
	closeOne sync.Once
	closedCh chan struct{}
}

func newFakeWS() *fakeWS {
	return &fakeWS{closedCh: make(chan struct{})}
}

func (f *fakeWS) Write(_ context.Context, _ websocket.MessageType, p []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return errors.New("connection closed")
	}
	f.msgs = append(f.msgs, append([]byte(nil), p...))
	return nil
}

func (f *fakeWS) CloseNow() error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	f.closeOne.Do(func() { close(f.closedCh) })
	return nil
}

func (f *fakeWS) envelopes(t *testing.T) []api.Envelope {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]api.Envelope, 0, len(f.msgs))
	for _, raw := range f.msgs {
		var env api.Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("fakeWS message is not an envelope: %v", err)
		}
		out = append(out, env)
	}
	return out
}

func waitFor(t *testing.T, timeout time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestGatewaySendUnknownWorker(t *testing.T) {
	gw := NewGateway(nil)
	err := gw.Send("wrk_missing", api.Envelope{Type: api.MessagePing})
	if !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Send error = %v, want ErrNotConnected", err)
	}
}

func TestGatewayReplacesConnection(t *testing.T) {
	gw := NewGateway(nil)
	gw.pingFor = time.Hour // keep the test free of background pings

	first := newFakeWS()
	gw.Attach("wrk_1", first)
	if err := gw.Send("wrk_1", api.Envelope{Type: api.MessagePing}); err != nil {
		t.Fatalf("Send to first connection: %v", err)
	}
	waitFor(t, time.Second, "first connection to receive ping", func() bool {
		return len(first.envelopes(t)) == 1
	})

	second := newFakeWS()
	gw.Attach("wrk_1", second)

	select {
	case <-first.closedCh:
	case <-time.After(time.Second):
		t.Fatal("old connection was not closed when a new one replaced it")
	}

	if err := gw.Send("wrk_1", api.Envelope{Type: api.MessagePing}); err != nil {
		t.Fatalf("Send to replacement connection: %v", err)
	}
	waitFor(t, time.Second, "replacement connection to receive ping", func() bool {
		return len(second.envelopes(t)) == 1
	})
	if got := len(first.envelopes(t)); got != 1 {
		t.Errorf("old connection received %d messages, want 1", got)
	}
}

func TestGatewayDetachDoesNotRemoveReplacement(t *testing.T) {
	gw := NewGateway(nil)
	gw.pingFor = time.Hour

	first := newFakeWS()
	second := newFakeWS()
	gw.Attach("wrk_1", first)
	gw.Attach("wrk_1", second)

	// The old connection's read loop may finish after the replacement is
	// attached; Detach must not delete the new connection.
	gw.Detach("wrk_1", first)
	if !gw.Connected("wrk_1") {
		t.Fatal("Detach removed the replacement connection")
	}

	gw.Detach("wrk_1", second)
	if gw.Connected("wrk_1") {
		t.Fatal("Detach did not remove the current connection")
	}
}

func TestGatewayCloseAll(t *testing.T) {
	gw := NewGateway(nil)
	gw.pingFor = time.Hour

	a := newFakeWS()
	b := newFakeWS()
	gw.Attach("wrk_a", a)
	gw.Attach("wrk_b", b)

	gw.CloseAll()

	for name, ws := range map[string]*fakeWS{"a": a, "b": b} {
		select {
		case <-ws.closedCh:
		case <-time.After(time.Second):
			t.Fatalf("connection %s was not closed by CloseAll", name)
		}
	}
	if gw.Connected("wrk_a") || gw.Connected("wrk_b") {
		t.Fatal("CloseAll left connections registered")
	}
}
