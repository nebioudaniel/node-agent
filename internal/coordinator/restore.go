package coordinator

import (
	"time"

	"node-agent/internal/coordinator/registry"
)

// RestoreWorkers adds persisted workers as OFFLINE until their first fresh
// heartbeat. On a coordinator restart, a stored LastSeen could otherwise make
// a dead agent look online. Model state is cleared; the agent re-reports it on
// reconnect. lastSeenStamp is injectable for tests; production passes
// time.Now().
func RestoreWorkers(reg *registry.Registry, workers []registry.Worker, lastSeenStamp time.Time) {
	if lastSeenStamp.IsZero() {
		lastSeenStamp = time.Now()
	}
	offlineAt := lastSeenStamp.Add(-registry.OfflineAfter - time.Second)
	for _, w := range workers {
		w.LastSeen = offlineAt
		w.ModelState = nil
		reg.Add(w)
	}
}
