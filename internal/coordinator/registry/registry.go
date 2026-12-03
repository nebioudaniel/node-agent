package registry

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"sort"
	"sync"
	"time"

	"node-agent/internal/api"
)

// Persister is the subset of durable storage the registry needs. The store
// package satisfies it; the registry never imports pgx or SQL.
type Persister interface {
	SaveWorker(ctx context.Context, worker Worker) error
	TouchLastSeen(ctx context.Context, seen map[string]time.Time) error
}

// ErrUnknownWorker is returned when a worker id is not in the registry.
// Callers (e.g. the HTTP handler) decide what status code to map it to.
var ErrUnknownWorker = errors.New("unknown worker")

// Worker is the stored record. It includes SecretHash (never the plain
// secret) and the full last heartbeat. Status is not stored: it is derived
// from LastSeen on every read.
type Worker struct {
	ID            string            `json:"id"`
	Hostname      string            `json:"hostname"`
	OS            string            `json:"os"`
	Arch          string            `json:"arch"`
	CPUModel      string            `json:"cpu_model"`
	CPUCores      int               `json:"cpu_cores"`
	RAMTotalBytes uint64            `json:"ram_total_bytes"`
	Labels        map[string]string `json:"labels"`
	SecretHash    [32]byte          `json:"secret_hash"`
	LastSeen      time.Time         `json:"last_seen"`
	Last          api.Heartbeat     `json:"last"`
	// ModelState is the latest model_state reported over the command
	// channel. It is nil until the worker reports one.
	ModelState *api.ModelState `json:"model_state,omitempty"`
}

// View is what leaves the registry: same fields as Worker, but SecretHash is
// omitted and Status is computed on read. Callers receive a copy, not a
// reference to live storage, so they cannot mutate internal state or read
// the secret hash.
type View struct {
	ID            string            `json:"id"`
	Hostname      string            `json:"hostname"`
	OS            string            `json:"os"`
	Arch          string            `json:"arch"`
	CPUModel      string            `json:"cpu_model"`
	CPUCores      int               `json:"cpu_cores"`
	RAMTotalBytes uint64            `json:"ram_total_bytes"`
	Labels        map[string]string `json:"labels"`
	LastSeen      time.Time         `json:"last_seen"`
	Last          api.Heartbeat     `json:"last"`
	ModelState    *api.ModelState   `json:"model_state,omitempty"`
	Status        string            `json:"status"`
}

// Registry is an in-memory, concurrency-safe worker store. It knows nothing
// about HTTP — it only stores workers and hands out read-only views.
type Registry struct {
	mu      sync.RWMutex
	workers map[string]*Worker
	now     func() time.Time
	// reported maps worker id -> last status reported by Sweep.
	reported map[string]string
	// persist is optional durable storage. nil means in-memory only.
	persist Persister
	// dirty maps worker id -> LastSeen waiting to be flushed in one batch.
	dirty map[string]time.Time
}

// New creates an in-memory Registry. now is the clock used to stamp LastSeen
// and to compute status. If now is nil, time.Now is used.
func New(now func() time.Time) *Registry {
	return NewWithStore(now, nil)
}

// NewWithStore creates a Registry backed by p. A nil p keeps it in-memory.
func NewWithStore(now func() time.Time, p Persister) *Registry {
	if now == nil {
		now = time.Now
	}
	return &Registry{
		workers:  make(map[string]*Worker),
		now:      now,
		reported: make(map[string]string),
		persist:  p,
		dirty:    make(map[string]time.Time),
	}
}

// HashSecret returns the sha256 digest of secret as a fixed-size [32]byte.
// Only the hash is ever stored; the plain secret is never persisted.
func HashSecret(secret string) [32]byte {
	return sha256.Sum256([]byte(secret))
}

// Add restores a worker loaded from durable storage. LastSeen is kept as-is,
// so a restarted coordinator does not pretend the worker is online until a
// fresh heartbeat arrives. The worker's maps and slices are copied.
func (r *Registry) Add(w Worker) {
	w.Labels = copyLabels(w.Labels)
	w.Last.LoadedModels = append([]string(nil), w.Last.LoadedModels...)
	if w.Last.WorkerID == "" {
		w.Last.WorkerID = w.ID
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.workers[w.ID] = &w
	r.reported[w.ID] = "pending"
}

// RecordHeartbeat updates a worker's liveness from a validated heartbeat.
// LastSeen is stamped with the coordinator's receive time (now()), never
// hb.SentAt, so agent clock skew cannot affect liveness. It UPDATES the
// existing worker in place, preserving registration fields (Hostname, OS,
// Arch, CPUModel, Labels) and SecretHash — it does not reset the secret or
// erase registration data. If the worker doesn't exist, it is created.
//
// Heartbeats only mark the worker dirty; Flush writes the batch later.
func (r *Registry) RecordHeartbeat(id string, hb api.Heartbeat) {
	now := r.now()

	r.mu.Lock()
	defer r.mu.Unlock()

	w, ok := r.workers[id]
	if !ok {
		w = &Worker{ID: id}
		r.workers[id] = w
		r.reported[id] = "pending" // last REPORTED starts at pending
	}

	w.RAMTotalBytes = hb.RAMTotalBytes
	w.LastSeen = now
	w.Last = hb
	r.dirty[id] = now
}

// SetModelState stores the latest model lifecycle report for id. It returns
// ErrUnknownWorker if the worker is not registered. The value is copied so a
// caller cannot mutate the registry through the pointer it passed in.
func (r *Registry) SetModelState(id string, state api.ModelState) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	w, ok := r.workers[id]
	if !ok {
		return ErrUnknownWorker
	}
	cp := state
	w.ModelState = &cp
	return nil
}

// CheckSecret returns true if id exists and the sha256 of secret matches the
// stored SecretHash, compared in constant time to avoid timing attacks.
func (r *Registry) CheckSecret(id string, secret string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	w, ok := r.workers[id]
	if !ok {
		return false
	}
	got := HashSecret(secret)
	return subtle.ConstantTimeCompare(w.SecretHash[:], got[:]) == 1
}

// FindBySecret returns the id of the worker whose secret hashes to the given
// secret. It compares every stored hash in constant time so timing does not
// reveal how many workers exist or which one matched. The bool is false when
// no worker matches.
func (r *Registry) FindBySecret(secret string) (id string, ok bool) {
	got := HashSecret(secret)

	r.mu.RLock()
	defer r.mu.RUnlock()

	var found int
	for workerID, w := range r.workers {
		if subtle.ConstantTimeCompare(w.SecretHash[:], got[:]) == 1 {
			id = workerID
			found = 1
		}
	}
	return id, found == 1
}

// Get returns a defensive copy of the worker as a View, or ErrUnknownWorker
// if id is not present. Status is computed on read from LastSeen and now().
func (r *Registry) Get(id string) (*View, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	w, ok := r.workers[id]
	if !ok {
		return nil, ErrUnknownWorker
	}
	return r.toView(w), nil
}

// List returns a defensive copy of all workers as Views, sorted by Hostname
// then ID. Status is computed on read for each worker.
func (r *Registry) List() []*View {
	r.mu.RLock()
	defer r.mu.RUnlock()

	views := make([]*View, 0, len(r.workers))
	for _, w := range r.workers {
		views = append(views, r.toView(w))
	}
	sort.Slice(views, func(i, j int) bool {
		if views[i].Hostname != views[j].Hostname {
			return views[i].Hostname < views[j].Hostname
		}
		return views[i].ID < views[j].ID
	})
	return views
}

// Register creates a new worker record from registration data. It stores only
// the SHA-256 hash of the secret; the plain secret is returned once by the
// handler and never persisted. If a store is configured, the worker is saved
// before it becomes visible in memory. Status is computed on read via
// StatusFor. Caller must not hold the lock.
func (r *Registry) Register(id, hostname, os, arch string, cpuModel string, cpuCores int, ramTotalBytes uint64, labels map[string]string, secretHash [32]byte) error {
	return r.RegisterContext(context.Background(), id, hostname, os, arch, cpuModel, cpuCores, ramTotalBytes, labels, secretHash)
}

// RegisterContext is Register with a caller-supplied context for persistence.
func (r *Registry) RegisterContext(ctx context.Context, id, hostname, os, arch string, cpuModel string, cpuCores int, ramTotalBytes uint64, labels map[string]string, secretHash [32]byte) error {
	w := &Worker{
		ID:            id,
		Hostname:      hostname,
		OS:            os,
		Arch:          arch,
		CPUModel:      cpuModel,
		CPUCores:      cpuCores,
		RAMTotalBytes: ramTotalBytes,
		Labels:        copyLabels(labels),
		SecretHash:    secretHash,
		LastSeen:      time.Time{}, // zero: no heartbeat yet -> "pending"
	}

	if r.persist != nil {
		if err := r.persist.SaveWorker(ctx, *w); err != nil {
			return err
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.workers[id] = w
	r.reported[id] = "pending" // last REPORTED starts at pending
	return nil
}

// toView builds a View from a Worker, copying maps and slices so the caller
// cannot mutate internal state. It does not include SecretHash. Status is
// computed from LastSeen using the injected clock. Caller must hold the
// registry lock (RLock or Lock) when calling this.
func (r *Registry) toView(w *Worker) *View {
	labels := make(map[string]string, len(w.Labels))
	for k, v := range w.Labels {
		labels[k] = v
	}
	loaded := make([]string, len(w.Last.LoadedModels))
	copy(loaded, w.Last.LoadedModels)

	last := w.Last
	last.LoadedModels = loaded

	var modelState *api.ModelState
	if w.ModelState != nil {
		cp := *w.ModelState
		modelState = &cp
	}

	return &View{
		ID:            w.ID,
		Hostname:      w.Hostname,
		OS:            w.OS,
		Arch:          w.Arch,
		CPUModel:      w.CPUModel,
		CPUCores:      w.CPUCores,
		RAMTotalBytes: w.RAMTotalBytes,
		Labels:        labels,
		LastSeen:      w.LastSeen,
		Last:          last,
		ModelState:    modelState,
		Status:        StatusFor(w.LastSeen, r.now()),
	}
}

func copyLabels(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
