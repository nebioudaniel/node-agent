package registry

import (
	"context"
	"log/slog"
	"time"
)

// Flush writes all pending LastSeen values in one batch. It clears the dirty
// set before writing; if the write fails, the batch is merged back so a later
// attempt can retry without losing newer heartbeats.
func (r *Registry) Flush(ctx context.Context) error {
	if r.persist == nil {
		return nil
	}

	r.mu.Lock()
	if len(r.dirty) == 0 {
		r.mu.Unlock()
		return nil
	}
	batch := make(map[string]time.Time, len(r.dirty))
	for id, seen := range r.dirty {
		batch[id] = seen
	}
	r.dirty = make(map[string]time.Time)
	r.mu.Unlock()

	if err := r.persist.TouchLastSeen(ctx, batch); err != nil {
		r.mu.Lock()
		for id, seen := range batch {
			if current, ok := r.dirty[id]; !ok || seen.After(current) {
				r.dirty[id] = seen
			}
		}
		r.mu.Unlock()
		return err
	}
	return nil
}

// RunFlusher flushes dirty LastSeen values every `every`, and once more when
// ctx is cancelled. It never writes per heartbeat. The final flush uses a
// fresh timeout so it can still run during graceful shutdown.
func RunFlusher(ctx context.Context, r *Registry, every time.Duration, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	if every <= 0 {
		every = 15 * time.Second
	}

	ticker := time.NewTicker(every)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := r.Flush(flushCtx); err != nil {
				log.Error("final last-seen flush failed", "err", err)
			}
			cancel()
			return
		case <-ticker.C:
			if err := r.Flush(ctx); err != nil {
				log.Error("last-seen flush failed", "err", err)
			}
		}
	}
}
