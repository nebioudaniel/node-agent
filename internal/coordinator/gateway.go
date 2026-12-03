package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/coder/websocket"

	"node-agent/internal/api"
)

// ErrNotConnected is returned by Gateway.Send when a worker has no live
// command channel. Callers map it to 409: the worker may exist but it cannot
// receive commands right now.
var ErrNotConnected = errors.New("worker not connected")

const (
	// gatewaySendBuffer is small on purpose. A worker that cannot keep up is
	// dropped and reconnects instead of growing coordinator memory.
	gatewaySendBuffer = 32
	gatewayWriteWait  = 10 * time.Second
	gatewayPingEvery  = 30 * time.Second
	gatewayReadWait   = 90 * time.Second
	gatewayReadLimit  = 1 << 20 // 1 MiB
)

// wsWriter is the subset of *websocket.Conn the gateway needs. The interface
// keeps the writer loop unit-testable without a real network connection.
type wsWriter interface {
	Write(ctx context.Context, typ websocket.MessageType, p []byte) error
	CloseNow() error
}

// Gateway owns at most one command connection per worker. It serialises all
// writes for a connection through a single goroutine, because WebSocket
// permits only one concurrent writer.
type Gateway struct {
	mu      sync.Mutex
	conns   map[string]*gatewayConn
	pongs   map[string]time.Time
	log     *slog.Logger
	pingFor time.Duration
}

type gatewayConn struct {
	ws   wsWriter
	send chan []byte
	done chan struct{}
	once sync.Once
}

// NewGateway returns an empty gateway. log defaults to slog.Default().
func NewGateway(log *slog.Logger) *Gateway {
	if log == nil {
		log = slog.Default()
	}
	return &Gateway{
		conns:   make(map[string]*gatewayConn),
		pongs:   make(map[string]time.Time),
		log:     log,
		pingFor: gatewayPingEvery,
	}
}

// Attach registers ws as the current connection for workerID. Any previous
// connection for the same worker is closed first, so a reconnecting agent
// immediately takes over and the coordinator never writes to a stale socket.
func (g *Gateway) Attach(workerID string, ws wsWriter) {
	c := &gatewayConn{
		ws:   ws,
		send: make(chan []byte, gatewaySendBuffer),
		done: make(chan struct{}),
	}

	g.mu.Lock()
	old := g.conns[workerID]
	g.conns[workerID] = c
	g.mu.Unlock()

	if old != nil {
		g.log.Info("replacing worker command channel", "worker", workerID)
		old.close()
	}

	go g.writeLoop(workerID, c)
}

// Detach removes ws if it is still the current connection. It is safe to call
// from a connection's own read loop: an old connection that was already
// replaced will not remove the newer one.
func (g *Gateway) Detach(workerID string, ws wsWriter) {
	g.mu.Lock()
	c := g.conns[workerID]
	if c != nil && c.ws == ws {
		delete(g.conns, workerID)
	}
	g.mu.Unlock()

	if c != nil && c.ws == ws {
		c.close()
	}
}

// Send enqueues msg for workerID. It returns ErrNotConnected when the worker
// has no live channel. A full send buffer means the peer is not keeping up:
// the connection is dropped and the worker can reconnect and resync.
func (g *Gateway) Send(workerID string, msg api.Envelope) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}

	g.mu.Lock()
	c := g.conns[workerID]
	g.mu.Unlock()
	if c == nil {
		return ErrNotConnected
	}

	select {
	case <-c.done:
		return ErrNotConnected
	default:
	}

	select {
	case c.send <- data:
		return nil
	case <-c.done:
		return ErrNotConnected
	default:
		g.log.Warn("worker command buffer full; dropping connection", "worker", workerID)
		g.drop(workerID, c)
		return ErrNotConnected
	}
}

// Connected reports whether workerID has a live command channel.
func (g *Gateway) Connected(workerID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, ok := g.conns[workerID]
	return ok
}

// CloseAll closes every live command channel. It is called during coordinator
// shutdown so agents notice the restart immediately instead of waiting for a
// TCP timeout, and it is used by restart tests.
func (g *Gateway) CloseAll() {
	g.mu.Lock()
	conns := make([]*gatewayConn, 0, len(g.conns))
	for _, c := range g.conns {
		conns = append(conns, c)
	}
	g.conns = make(map[string]*gatewayConn)
	g.mu.Unlock()

	for _, c := range conns {
		c.close()
	}
}

// MarkPong records that workerID answered a ping. It is used by the
// connection read loop and is useful for liveness diagnostics in tests.
func (g *Gateway) MarkPong(workerID string) {
	g.mu.Lock()
	g.pongs[workerID] = time.Now()
	g.mu.Unlock()
}

// LastPong returns the last time workerID answered a ping, or the zero time.
func (g *Gateway) LastPong(workerID string) time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.pongs[workerID]
}

func (g *Gateway) writeLoop(workerID string, c *gatewayConn) {
	ticker := time.NewTicker(g.pingFor)
	defer ticker.Stop()

	for {
		select {
		case <-c.done:
			return
		case data := <-c.send:
			if err := g.write(c, data); err != nil {
				g.log.Warn("worker command write failed", "worker", workerID, "err", err)
				g.drop(workerID, c)
				return
			}
		case <-ticker.C:
			ping, err := json.Marshal(api.Envelope{Type: api.MessagePing})
			if err != nil {
				continue
			}
			if err := g.write(c, ping); err != nil {
				g.log.Warn("worker ping failed", "worker", workerID, "err", err)
				g.drop(workerID, c)
				return
			}
		}
	}
}

func (g *Gateway) write(c *gatewayConn, data []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), gatewayWriteWait)
	defer cancel()
	return c.ws.Write(ctx, websocket.MessageText, data)
}

// drop closes c and removes it only if it is still the current connection.
func (g *Gateway) drop(workerID string, c *gatewayConn) {
	g.mu.Lock()
	if g.conns[workerID] == c {
		delete(g.conns, workerID)
	}
	g.mu.Unlock()
	c.close()
}

func (c *gatewayConn) close() {
	c.once.Do(func() {
		close(c.done)
		_ = c.ws.CloseNow()
	})
}
