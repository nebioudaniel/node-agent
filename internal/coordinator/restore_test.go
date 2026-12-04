package coordinator

import (
	"testing"
	"time"

	"node-agent/internal/api"
	"node-agent/internal/coordinator/registry"
)

func TestRestoreWorkersOfflineUntilHeartbeat(t *testing.T) {
	reg := registry.New(func() time.Time { return time.Unix(2000, 0) })
	w := registry.Worker{
		ID:         "wrk_1",
		Hostname:   "host",
		LastSeen:   time.Unix(1000, 0),
		ModelState: &api.ModelState{Name: "tiny", State: api.ModelStateReady},
	}

	RestoreWorkers(reg, []registry.Worker{w}, time.Unix(2000, 0))

	view, err := reg.Get("wrk_1")
	if err != nil {
		t.Fatalf("get restored worker: %v", err)
	}
	if view.Status != "offline" {
		t.Fatalf("status after restore = %q, want offline", view.Status)
	}
	if !view.LastSeen.Before(time.Unix(2000, 0)) {
		t.Errorf("LastSeen = %v, want an old timestamp", view.LastSeen)
	}
	if view.ModelState != nil {
		t.Errorf("model state after restore = %+v, want nil", view.ModelState)
	}

	reg.RecordHeartbeat("wrk_1", api.Heartbeat{
		WorkerID: "wrk_1", RAMTotalBytes: 8_000_000_000, RAMAvailableBytes: 4_000_000_000,
	})
	view, _ = reg.Get("wrk_1")
	if view.Status != "online" {
		t.Errorf("status after heartbeat = %q, want online", view.Status)
	}
}
