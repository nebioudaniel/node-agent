package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"net/http"
	"sync"
	"time"

	"node-agent/internal/api"
	"node-agent/internal/metrics"
	"node-agent/internal/specs"
)

// Sentinel errors returned by sendHeartbeat for 401 and 404.
var (
	ErrUnauthorized  = errors.New("unauthorized")
	ErrUnknownWorker = errors.New("unknown worker")
	errBadRequest    = errors.New("bad request")
)

// Client is the agent's coordinator client. It owns identity, the HTTP client,
// and the heartbeat loop.
type Client struct {
	base              string
	http              *http.Client // 5s timeout
	idMu              sync.RWMutex
	id                *Identity
	dir               string
	log               *slog.Logger
	heartbeatInterval time.Duration // unexported; tests may set (default 5s)
	sampler           Sampler       // nil -> placeholder metrics in heartbeats
	loadedModels      func() []string
	version           string
}

// identity returns a copy of the current worker identity. The command channel
// and the heartbeat loop run in separate goroutines, so both read it through
// the mutex.
func (c *Client) identity() (Identity, bool) {
	c.idMu.RLock()
	defer c.idMu.RUnlock()
	if c.id == nil {
		return Identity{}, false
	}
	return *c.id, true
}

func (c *Client) setIdentity(id *Identity) {
	c.idMu.Lock()
	c.id = id
	c.idMu.Unlock()
}

// Sampler provides the latest resource usage snapshot that goes into a
// heartbeat. *metrics.Sampler satisfies it; tests substitute a fake so they
// stay deterministic.
type Sampler interface {
	Latest() metrics.Snapshot
}

const (
	backoffBase = 100 * time.Millisecond
	backoffMax  = 5 * time.Second
)

// NewClient creates a Client. log defaults to slog.Default() if nil.
// heartbeatInterval defaults to 5s.
func NewClient(base, dataDir string, log *slog.Logger) *Client {
	if log == nil {
		log = slog.Default()
	}
	return &Client{
		base:              base,
		http:              &http.Client{Timeout: 5 * time.Second},
		dir:               dataDir,
		log:               log,
		heartbeatInterval: 5 * time.Second,
	}
}

// SetHeartbeatInterval overrides the delay between heartbeats. It is intended
// for tests that need fast heartbeats and must be called before Run. Values
// less than or equal to zero are ignored.
func (c *Client) SetHeartbeatInterval(d time.Duration) {
	if d > 0 {
		c.heartbeatInterval = d
	}
}

// SetSampler sets the source of the latest resource usage snapshot that the
// heartbeat is built from. It is intended for the agent wiring and for tests
// that need deterministic numbers. A nil sampler keeps the placeholder metrics.
func (c *Client) SetSampler(s Sampler) {
	c.sampler = s
}

// SetLoadedModels installs the source of model names reported in heartbeats.
// The agent passes the supervisor's LoadedModels so the coordinator sees the
// models llama-server is actually serving.
func (c *Client) SetLoadedModels(f func() []string) {
	c.loadedModels = f
}

// SetVersion records the build version sent in every heartbeat. It is set from
// the -ldflags value by cmd/agent.
func (c *Client) SetVersion(v string) {
	c.version = v
}

// currentModels returns a non-nil snapshot for the heartbeat. Tests can read
// LoadedModels without special-casing a nil source.
func (c *Client) currentModels() []string {
	if c.loadedModels == nil {
		return []string{}
	}
	models := c.loadedModels()
	if models == nil {
		return []string{}
	}
	return models
}

// TokenFunc returns a function that yields the current worker secret. The model
// store uses it so a download always carries the secret from the latest
// identity, including after re-registration.
func (c *Client) TokenFunc() func() string {
	return func() string {
		id, ok := c.identity()
		if !ok {
			return ""
		}
		return id.Secret
	}
}

// latestSnapshot returns the snapshot a heartbeat should be built from. It
// prefers the injected sampler and falls back to placeholder metrics derived
// from the collected specs when no sampler is set. RAMAvailableBytes is clamped
// so it can never exceed RAMTotalBytes.
func (c *Client) latestSnapshot(s specs.Specs) metrics.Snapshot {
	if c.sampler == nil {
		return metrics.Snapshot{CPUPercent: 0, RAMTotalBytes: s.TotalRAM, RAMAvailableBytes: s.TotalRAM}
	}
	snap := c.sampler.Latest()
	if snap.RAMAvailableBytes > snap.RAMTotalBytes {
		snap.RAMAvailableBytes = snap.RAMTotalBytes
	}
	return snap
}

// Register creates a new worker identity via the coordinator and saves it.
func (c *Client) Register(ctx context.Context, token string, s specs.Specs) error {
	body := api.RegisterRequest{JoinToken: token, Specs: s}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/v1/workers/register", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("register: unexpected status %d", resp.StatusCode)
	}

	var rr api.RegisterResponse
	if err := json.NewDecoder(resp.Body).Decode(&rr); err != nil {
		return err
	}

	c.setIdentity(&Identity{WorkerID: rr.WorkerID, Secret: rr.Secret})
	id, _ := c.identity()
	if err := SaveIdentity(c.dir, id); err != nil {
		return err
	}
	return nil
}

// sendHeartbeat sends one heartbeat and returns the coordinator's response.
func (c *Client) sendHeartbeat(ctx context.Context, hb api.Heartbeat) (api.HeartbeatResponse, error) {
	id, ok := c.identity()
	if !ok {
		return api.HeartbeatResponse{}, errors.New("no identity")
	}

	b, err := json.Marshal(hb)
	if err != nil {
		return api.HeartbeatResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/v1/workers/"+id.WorkerID+"/heartbeat", bytes.NewReader(b))
	if err != nil {
		return api.HeartbeatResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+id.Secret)

	resp, err := c.http.Do(req)
	if err != nil {
		return api.HeartbeatResponse{}, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		var hr api.HeartbeatResponse
		if err := json.NewDecoder(resp.Body).Decode(&hr); err != nil {
			return api.HeartbeatResponse{}, err
		}
		return hr, nil
	case http.StatusUnauthorized:
		return api.HeartbeatResponse{}, ErrUnauthorized
	case http.StatusNotFound:
		return api.HeartbeatResponse{}, ErrUnknownWorker
	case http.StatusBadRequest:
		return api.HeartbeatResponse{}, errBadRequest
	default:
		return api.HeartbeatResponse{}, fmt.Errorf("heartbeat: unexpected status %d", resp.StatusCode)
	}
}

// Run is the agent's main loop: load/register identity, then heartbeat forever
// until ctx is cancelled. Never exits because the coordinator is down.
func (c *Client) Run(ctx context.Context, token string, s specs.Specs) {
	for {
		if ctx.Err() != nil {
			return
		}

		// Ensure we have an identity.
		if _, ok := c.identity(); !ok {
			id, err := LoadIdentity(c.dir)
			if err == nil {
				c.setIdentity(id)
				continue
			}
			if err != nil && !errors.Is(err, ErrNoIdentity) {
				c.log.Warn("load identity failed", "err", err)
			}

			// Register with backoff until success or ctx done.
			attempt := 0
			for {
				if _, ok := c.identity(); ok {
					break
				}
				if ctx.Err() != nil {
					return
				}
				if err := c.Register(ctx, token, s); err == nil {
					break
				} else {
					if ctx.Err() != nil {
						return
					}
					c.log.Warn("register failed", "err", err)
					attempt++
					d := Backoff(attempt, backoffBase, backoffMax, rand.Float64)
					timer := time.NewTimer(d)
					select {
					case <-ctx.Done():
						timer.Stop()
						return
					case <-timer.C:
					}
					timer.Stop()
				}
			}
			continue
		}

		// Heartbeat loop.
		attempt := 0
		seq := uint64(0)
	heartbeatLoop:
		for {
			if ctx.Err() != nil {
				return
			}

			// Wait for next heartbeat tick.
			timer := time.NewTimer(c.heartbeatInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			timer.Stop()

			if ctx.Err() != nil {
				return
			}

			seq++
			snap := c.latestSnapshot(s)
			id, _ := c.identity()
			hb := api.Heartbeat{
				WorkerID:          id.WorkerID,
				Seq:               seq,
				SentAt:            time.Now(),
				AgentVersion:      c.version,
				CPUPercent:        snap.CPUPercent,
				RAMTotalBytes:     snap.RAMTotalBytes,
				RAMAvailableBytes: snap.RAMAvailableBytes,
				ActiveTasks:       0,
				LoadedModels:      c.currentModels(),
			}

			resp, err := c.sendHeartbeat(ctx, hb)
			if err == nil {
				attempt = 0
				if resp.NextHeartbeatSeconds > 0 {
					next := time.Duration(resp.NextHeartbeatSeconds) * time.Second
					// Adopt the coordinator's hint without collapsing a
					// deliberately short test interval into a long wait.
					if next < c.heartbeatInterval {
						c.heartbeatInterval = next
					}
				}
				continue
			}

			if errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrUnknownWorker) {
				c.log.Warn("heartbeat auth failed", "err", err)
				c.setIdentity(nil)
				_ = DeleteIdentity(c.dir)
				break heartbeatLoop
			}

			if errors.Is(err, errBadRequest) {
				c.log.Error("agent payload bug", "err", err)
				continue
			}

			c.log.Warn("heartbeat failed", "err", err)
			attempt++
			d := Backoff(attempt, backoffBase, backoffMax, rand.Float64)
			bt := time.NewTimer(d)
			select {
			case <-ctx.Done():
				bt.Stop()
				return
			case <-bt.C:
			}
			bt.Stop()
		}
	}
}
