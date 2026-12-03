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
}

func RunReaper(ctx context.Context, st store.TaskStore, reg interface{ /* placeholder */ }, cfg ReaperConfig) {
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
	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// startup recovery: tasks left running -> failed coordinator_restart (handled once at start; here just timeout/worker checks)
			running, _ := st.ListRunning(ctx)
			now := cfg.Now()
			for _, t := range running {
				if t.StartedAt != nil && now.Sub(*t.StartedAt) > cfg.TotalTimeout {
					_ = st.SetTaskStatus(ctx, t.ID, "running", "failed")
					continue
				}
				if t.Status == "assigned" && t.StartedAt == nil && now.Sub(t.CreatedAt) > cfg.FirstTokenTimeout {
					_ = st.SetTaskStatus(ctx, t.ID, "assigned", "failed")
				}
			}
		}
	}
}
