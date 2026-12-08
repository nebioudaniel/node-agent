package coordinator

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/coder/websocket"

	"node-agent/internal/api"
	"node-agent/internal/coordinator/registry"
	"node-agent/internal/coordinator/store"
)

func newWSTestServer(t *testing.T) (*registry.Registry, *Gateway, *httptest.Server, string, string) {
	t.Helper()

	reg := registry.New(nil)
	id := "wrk_ws_test"
	secret := "ws-secret-1"
	if err := reg.Register(id, "ws-host", "test", "test", "test-cpu", 4, 8_000_000_000, nil, registry.HashSecret(secret)); err != nil {
		t.Fatalf("register worker: %v", err)
	}

	gw := NewGateway(nil)
	models := NewModelService(store.NewMemoryModelStore(), t.TempDir())
	srv := httptest.NewServer(NewHandlerWithGateway(reg, NewTokenStore(nil), NewMemoryUserStore(), NewMemorySessionStore(), models, gw))
	t.Cleanup(func() {
		gw.CloseAll()
		srv.Close()
	})
	return reg, gw, srv, id, secret
}

func wsURL(t *testing.T, base, workerID string) string {
	t.Helper()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}
	u.Scheme = "ws"
	u.Path = "/v1/workers/" + workerID + "/connect"
	return u.String()
}

func dialWS(t *testing.T, base, workerID, secret string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, wsURL(t, base, workerID), &websocket.DialOptions{
		HTTPHeader:      http.Header{"Authorization": []string{"Bearer " + secret}},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func readEnvelope(t *testing.T, conn *websocket.Conn) api.Envelope {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	typ, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read envelope: %v", err)
	}
	if typ != websocket.MessageText {
		t.Fatalf("message type = %v, want text", typ)
	}
	var env api.Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	return env
}

func writeEnvelopeT(t *testing.T, conn *websocket.Conn, env api.Envelope) {
	t.Helper()
	data, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("encode envelope: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
		t.Fatalf("write envelope: %v", err)
	}
}

func waitConnected(t *testing.T, gw *Gateway, id string) {
	t.Helper()
	waitFor(t, 3*time.Second, "gateway to see the connection", func() bool {
		return gw.Connected(id)
	})
}

func TestWebSocketPingPong(t *testing.T) {
	_, gw, srv, id, secret := newWSTestServer(t)
	conn := dialWS(t, srv.URL, id, secret)
	waitConnected(t, gw, id)

	if err := gw.Send(id, api.Envelope{Type: api.MessagePing}); err != nil {
		t.Fatalf("Send ping: %v", err)
	}
	env := readEnvelope(t, conn)
	if env.Type != api.MessagePing {
		t.Fatalf("received type %q, want %q", env.Type, api.MessagePing)
	}

	writeEnvelopeT(t, conn, api.Envelope{Type: api.MessagePong})
	waitFor(t, 3*time.Second, "coordinator to record pong", func() bool {
		return !gw.LastPong(id).IsZero()
	})

	// The read loop must still be alive after the pong.
	if err := gw.Send(id, api.Envelope{Type: api.MessagePing}); err != nil {
		t.Fatalf("Send second ping: %v", err)
	}
	if env := readEnvelope(t, conn); env.Type != api.MessagePing {
		t.Fatalf("second received type %q, want ping", env.Type)
	}
}

func TestWebSocketUnknownTypeDoesNotKillConnection(t *testing.T) {
	_, gw, srv, id, secret := newWSTestServer(t)
	conn := dialWS(t, srv.URL, id, secret)
	waitConnected(t, gw, id)

	writeEnvelopeT(t, conn, api.Envelope{Type: "not_a_real_command"})

	if err := gw.Send(id, api.Envelope{Type: api.MessagePing}); err != nil {
		t.Fatalf("Send ping after unknown type: %v", err)
	}
	if env := readEnvelope(t, conn); env.Type != api.MessagePing {
		t.Fatalf("received type %q, want ping", env.Type)
	}
}

func TestWebSocketStoresModelState(t *testing.T) {
	reg, gw, srv, id, secret := newWSTestServer(t)
	conn := dialWS(t, srv.URL, id, secret)
	waitConnected(t, gw, id)

	writeEnvelopeT(t, conn, api.Envelope{
		Type: api.MessageModelState,
		ModelState: &api.ModelState{
			Name:  "tiny",
			State: api.ModelStateReady,
		},
	})

	waitFor(t, 3*time.Second, "registry to store model state", func() bool {
		view, err := reg.Get(id)
		return err == nil && view.ModelState != nil && view.ModelState.State == api.ModelStateReady
	})
}

func TestWebSocketUnknownWorkerIs404Before401(t *testing.T) {
	_, _, srv, id, _ := newWSTestServer(t)

	// Unknown worker: 404 even without credentials.
	resp, err := http.Get(srv.URL + "/v1/workers/wrk_missing/connect")
	if err != nil {
		t.Fatalf("GET unknown worker: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown worker status = %d, want 404", resp.StatusCode)
	}

	// Known worker without a secret: 401.
	resp, err = http.Get(srv.URL + "/v1/workers/" + id + "/connect")
	if err != nil {
		t.Fatalf("GET known worker without auth: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("missing secret status = %d, want 401", resp.StatusCode)
	}
}

func TestWebSocketReconnectReplacesOldConnection(t *testing.T) {
	_, gw, srv, id, secret := newWSTestServer(t)

	first := dialWS(t, srv.URL, id, secret)
	waitConnected(t, gw, id)

	second := dialWS(t, srv.URL, id, secret)
	waitConnected(t, gw, id)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, _, err := first.Read(ctx); err == nil {
		t.Fatal("old connection stayed open after a replacement connected")
	}

	if err := gw.Send(id, api.Envelope{Type: api.MessagePing}); err != nil {
		t.Fatalf("Send to replacement: %v", err)
	}
	if env := readEnvelope(t, second); env.Type != api.MessagePing {
		t.Fatalf("replacement received %q, want ping", env.Type)
	}
}
