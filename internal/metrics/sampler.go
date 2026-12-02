// Package metrics collects the resource usage snapshots (CPU, RAM, disk) that
// the agent reports in its heartbeats.
package metrics

import (
	"context"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"
)

// Snapshot is one point-in-time resource reading for a worker machine.
type Snapshot struct {
	CPUPercent        float64
	RAMTotalBytes    uint64
	RAMAvailableBytes uint64
	DiskFreeBytes    uint64
}

// Sampler periodically measures the local machine and exposes the latest
// snapshot. The running window keeps the last few CPU readings so Latest can
// publish an average instead of trusting a single noisy sample.
type Sampler struct {
	mu      sync.RWMutex
	window []float64
	latest Snapshot
}

const (
	defaultInterval   = 2 * time.Second
	windowSize        = 3
	cpuMeasureFor     = time.Second
	diskUsagePath     = "/"
)

// NewSampler creates an empty Sampler. dataDir is accepted for future on-disk
// sample history; the running window lives in memory for now.
func NewSampler(dataDir string) *Sampler {
	return &Sampler{
		window: make([]float64, 0, windowSize),
	}
}

// Run measures the machine every `every` until the context is cancelled. It
// returns promptly on cancellation. A non-positive interval means the default.
func (s *Sampler) Run(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = defaultInterval
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.sample(ctx)
		}
	}
}

// sample measures the machine once and appends the CPU reading to the window
// and refreshes the RAM/disk fields of the latest snapshot. It is called by
// Run, never by Latest.
func (s *Sampler) sample(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()

	percent, err := cpu.PercentWithContext(ctx, cpuMeasureFor, false)
	if err != nil || len(percent) == 0 {
		return // keep the last known good snapshot
	}
	s.window = append(s.window, percent[0])
	if len(s.window) > windowSize {
		s.window = s.window[1:]
	}

	vm, err := mem.VirtualMemory()
	if err != nil {
		return
	}
	s.latest.RAMTotalBytes = vm.Total
	s.latest.RAMAvailableBytes = vm.Available

	usage, err := disk.Usage(diskUsagePath)
	if err != nil {
		return
	}
	s.latest.DiskFreeBytes = usage.Free
}

// Latest returns a copy of the last measured snapshot. CPUPercent is the
// average of the last windowSize CPU readings; before the first sample it is
// zero. Latest never performs measurement itself, so it cannot block on gopsutil.
func (s *Sampler) Latest() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return Snapshot{
		CPUPercent:         Average(s.window),
		RAMTotalBytes:     s.latest.RAMTotalBytes,
		RAMAvailableBytes: s.latest.RAMAvailableBytes,
		DiskFreeBytes:     s.latest.DiskFreeBytes,
	}
}

// Average returns the mean of v. An empty slice yields 0. It is pure: it never
// mutates or measures anything.
func Average(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sum := 0.0
	for _, x := range v {
		sum += x
	}
	return sum / float64(len(v))
}
