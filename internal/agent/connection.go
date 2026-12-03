package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"path"
	"time"

	"github.com/coder/websocket"

	"node-agent/internal/api"
)

const (
	commandDialWait  = 10 * time.Second
	commandWriteWait = 10 * time.Second
	commandReadWait  = 90 * time.Second
	commandReadLimit = 1 << 20 // 1 MiB
	commandRetryWait = 200 * time.Millisecond
)

// RunCommands keeps a command WebSocket open for the life of ctx. It
// reconnects forever with Backoff, so a coordinator restart is a non-event for
// the agent. It never returns because the coordinator is down.
func (c *Client) RunCommands(ctx context.Context, handler *CommandHandler) {
	if handler == nil {
		return
	}

	attempt := 0
	for {
		if ctx.Err() != nil {
			return
		}

		id, ok := c.identity()
		if !ok {
			// Run may still be registering. A saved identity is enough to
			// connect before the first heartbeat.
			if saved, err := LoadIdentity(c.dir); err == nil {
				c.setIdentity(saved)
				continue
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(commandRetryWait):
			}
			continue
		}

		connected, err := c.connectOnce(ctx, id, handler)
		if ctx.Err() != nil {
			return
		}

		attempt++
		if connected {
			// A successful dial earns a fresh backoff budget. If the socket
			// dies immediately we still wait at least the base delay.
			attempt = 1
		}
		delay := Backoff(attempt, backoffBase, backoffMax, rand.Float64)
		c.log.Warn("command channel disconnected; reconnecting",
			"worker", id.WorkerID, "err", err, "backoff", delay)

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		timer.Stop()
	}
}

// connectOnce dials the coordinator, installs the reply sender, and reads
// commands until the socket fails or ctx is canceled. The bool reports whether
// the dial itself succeeded.
func (c *Client) connectOnce(ctx context.Context, id Identity, handler *CommandHandler) (bool, error) {
	wsURL, err := commandURL(c.base, id.WorkerID)
	if err != nil {
		return false, err
	}

	dialCtx, cancel := context.WithTimeout(ctx, commandDialWait)
	conn, resp, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		HTTPHeader:      http.Header{"Authorization": []string{"Bearer " + id.Secret}},
		CompressionMode: websocket.CompressionDisabled,
	})
	cancel()
	if err != nil {
		if resp != nil {
			return false, fmt.Errorf("dial %s: status %d: %w", wsURL, resp.StatusCode, err)
		}
		return false, fmt.Errorf("dial %s: %w", wsURL, err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(commandReadLimit)

	handler.SetSender(func(env api.Envelope) error {
		return writeEnvelope(conn, env)
	})
	defer handler.SetSender(nil)
	handler.ReportCurrentState()

	// Tell the coordinator when the agent is shutting down, then close with a
	// proper handshake. connCtx stops this goroutine on an ordinary disconnect.
	connCtx, stopConn := context.WithCancel(context.Background())
	defer stopConn()
	go func() {
		select {
		case <-ctx.Done():
			_ = writeEnvelope(conn, api.Envelope{Type: api.MessageGoingAway})
			_ = conn.Close(websocket.StatusGoingAway, "agent shutting down")
		case <-connCtx.Done():
		}
	}()

	c.log.Info("command channel connected", "worker", id.WorkerID, "url", wsURL)

	for {
		readCtx, cancel := context.WithTimeout(ctx, commandReadWait)
		typ, data, err := conn.Read(readCtx)
		cancel()
		if err != nil {
			return true, err
		}
		if typ != websocket.MessageText {
			continue
		}

		var env api.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			c.log.Warn("invalid command from coordinator", "err", err)
			continue
		}
		handler.Handle(ctx, env)
	}
}

func writeEnvelope(conn *websocket.Conn, env api.Envelope) error {
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandWriteWait)
	defer cancel()
	return conn.Write(ctx, websocket.MessageText, data)
}

// commandURL converts the HTTP coordinator base URL into the WebSocket
// endpoint for one worker.
func commandURL(base, workerID string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("parse coordinator url: %w", err)
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	default:
		return "", fmt.Errorf("unsupported coordinator scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("coordinator url %q has no host", base)
	}
	u.Path = path.Join("/", u.Path, "v1", "workers", workerID, "connect")
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}
