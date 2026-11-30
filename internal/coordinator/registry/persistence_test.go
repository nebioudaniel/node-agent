package registry

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"node-agent/internal/api"
)

type fakeStore struct {
	mu sync.Mutex

	saved   []Worker
	touched []map[string]time.Time

	touchErrOnce bool
	touchErr     error
}

func (f *fakeStore) SaveWorker(ctx context.Context, worker Worker) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saved = append(f.saved, worker)
	return nil
}

func (f *fakeStore) TouchLastSeen(ctx context.Context, seen map[string]time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.touchErrOnce {
		f.touchErrOnce = false
		return f.touchErr
	}
	batch := make(map[string]time.Time, len(seen))
	for id, t := range seen {
		batch[id] = t
	}
	f.touched = append(f.touched, batch)
	return nil
}

func (f *fakeStore) savedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.saved)
}

func (f *fakeStore) touchCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.touched)
}

func (f *fakeStore) lastTouch() map[string]time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.touched) == 0 {
		return nil
	}
	return f.touched[len(f.touched)-1]
}

func TestRegisterSavesWorkerOnce(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
	fs := &fakeStore{}
	reg := NewWithStore(clock.Now, fs)

	if err := reg.Register("wrk-1", "host", "darwin", "amd64", "CPU", 4, 8_000_000_000, map[string]string{"pool": "gpu"}, HashSecret("secret")); err != nil {
		t.Fatalf("Register: %v", err)
	}

	if got := fs.savedCount(); got != 1 {
		t.Fatalf("SaveWorker calls = %d, want 1", got)
	}
	if _, err := reg.Get("wrk-1"); err != nil {
		t.Fatalf("worker missing from memory: %v", err)
	}
	if got := fs.touchCount(); got != 0 {
		t.Fatalf("registration touched LastSeen %d times, want 0", got)
	}
}

func TestHeartbeatsOnlyMarkDirtyThenFlushInOneBatch(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
	fs := &fakeStore{}
	reg := NewWithStore(clock.Now, fs)

	reg.RecordHeartbeat("wrk-1", api.Heartbeat{WorkerID: "wrk-1", RAMTotalBytes: 1})
	clock.Advance(time.Second)
	reg.RecordHeartbeat("wrk-1", api.Heartbeat{WorkerID: "wrk-1", RAMTotalBytes: 2})
	reg.RecordHeartbeat("wrk-2", api.Heartbeat{WorkerID: "wrk-2", RAMTotalBytes: 3})

	if got := fs.touchCount(); got != 0 {
		t.Fatalf("heartbeats wrote to the store %d times, want 0", got)
	}

	if err := reg.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if got := fs.touchCount(); got != 1 {
		t.Fatalf("TouchLastSeen calls = %d, want 1 batch", got)
	}
	batch := fs.lastTouch()
	if len(batch) != 2 {
		t.Fatalf("batch size = %d, want 2", len(batch))
	}
	if !batch["wrk-1"].Equal(clock.Now()) {
		t.Errorf("wrk-1 LastSeen = %v, want %v", batch["wrk-1"], clock.Now())
	}

	// A second flush with no new heartbeats must not hit the store.
	if err := reg.Flush(context.Background()); err != nil {
		t.Fatalf("second Flush: %v", err)
	}
	if got := fs.touchCount(); got != 1 {
		t.Fatalf("empty flush wrote %d batches, want 1 total", got)
	}
}

func TestFlushRestoresBatchAfterStoreError(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
	fs := &fakeStore{touchErrOnce: true, touchErr: errors.New("db down")}
	reg := NewWithStore(clock.Now, fs)

	reg.RecordHeartbeat("wrk-1", api.Heartbeat{WorkerID: "wrk-1", RAMTotalBytes: 1})
	if err := reg.Flush(context.Background()); err == nil {
		t.Fatal("Flush error = nil, want store error")
	}
	if got := fs.touchCount(); got != 0 {
		t.Fatalf("failed flush recorded %d touches, want 0", got)
	}

	if err := reg.Flush(context.Background()); err != nil {
		t.Fatalf("retry Flush: %v", err)
	}
	if got := fs.touchCount(); got != 1 {
		t.Fatalf("retry TouchLastSeen calls = %d, want 1", got)
	}
	if _, ok := fs.lastTouch()["wrk-1"]; !ok {
		t.Error("retry batch lost wrk-1")
	}
}

func TestAddKeepsOldLastSeenAndIsOffline(t *testing.T) {
	start := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	clock := newFakeClock(start)
	fs := &fakeStore{}
	reg := NewWithStore(clock.Now, fs)

	old := start.Add(-50 * time.Second)
	reg.Add(Worker{ID: "wrk-old", Hostname: "old", LastSeen: old, Labels: map[string]string{"pool": "gpu"}})

	v, err := reg.Get("wrk-old")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !v.LastSeen.Equal(old) {
		t.Errorf("LastSeen = %v, want old value %v", v.LastSeen, old)
	}
	if v.Status != "offline" {
		t.Errorf("status = %q, want offline", v.Status)
	}
	if got := fs.savedCount() + fs.touchCount(); got != 0 {
		t.Errorf("Add wrote to store %d times, want 0", got)
	}

	// The first sweep reports the restored worker's old state as a change.
	transitions := reg.Sweep()
	if len(transitions) != 1 || transitions[0].From != "pending" || transitions[0].To != "offline" {
		t.Fatalf("Sweep transitions = %#v, want pending->offline", transitions)
	}
}
