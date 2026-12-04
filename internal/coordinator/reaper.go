package coordinator

import (
	"context"
	"time"

	"node-agent/internal/coordinator/store"
)

type ReaperConfig struct {
	FirstTokenTimeout time.Duration
	TotalTimeout      time.Duration
	Interval          time.Duration
	Now               func() time.Time
	// OnTimeout is called after a timed-out task is marked failed. The chat
	// handler uses it to end the open SSE stream with an error event instead
	// of leaving the browser waiting.
	OnTimeout func(taskID, reason string)
}

// RunReaper marks stalled tasks as failed. It deliberately knows nothing about
// HTTP streams: the callback lets the coordinator notify them.
func RunReaper(ctx context.Context, st store.TaskStore, reg interface { /* placeholder */
}, cfg ReaperConfig) {
	if cfg.FirstTokenTimeout == 0 {
		cfg.FirstTokenTimeout = 60 * time.Second
	}
	if cfg.TotalTimeout == 0 {
		cfg.TotalTimeout = 300 * time.Second
	}
	if cfg.Interval == 0 {
		cfg.Interval = 5 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.OnTimeout == nil {
		cfg.OnTimeout = func(string, string) {}
	}

	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			running, _ := st.ListRunning(ctx)
			now := cfg.Now()
			for _, t := range running {
				if t.StartedAt != nil && now.Sub(*t.StartedAt) > cfg.TotalTimeout {
					if err := st.SetTaskStatus(ctx, t.ID, "running", "failed"); err == nil {
						cfg.OnTimeout(t.ID, "task timeout")
					}
					continue
				}
				if t.Status == "assigned" && t.StartedAt == nil && now.Sub(t.CreatedAt) > cfg.FirstTokenTimeout {
					if err := st.SetTaskStatus(ctx, t.ID, "assigned", "failed"); err == nil {
						cfg.OnTimeout(t.ID, "timeout waiting for first token")
					}
				}
			}
		}
	}
}
