package scheduler

import "testing"

func TestAllocatable(t *testing.T) {
	cases := []struct {
		avail, total, used uint64
		pct                int
		margin             uint64
		want               uint64
	}{
		{100, 100, 0, 80, 0, 80},
		{50, 100, 90, 80, 0, 0}, // used>budget
		{100, 100, 0, 80, 200, 0}, // margin>result
		{0, 100, 0, 80, 0, 0},
	}
	for _, c := range cases {
		got := Allocatable(c.avail, c.total, c.used, c.pct, c.margin)
		if got != c.want {
			t.Errorf("Allocatable(%d,%d,%d,%d,%d)=%d want %d", c.avail, c.total, c.used, c.pct, c.margin, got, c.want)
		}
	}
}

func TestPick(t *testing.T) {
	m := Model{Name: "m", MinRAMBytes: 10}
	// no candidates
	if _, ok := Pick(nil, m); ok {
		t.Fatal("expected false")
	}
	// all offline
	cands := []Candidate{{ID: "a", Status: "offline", MaxTasks: 1, AllocatableRAM: 100}}
	if _, ok := Pick(cands, m); ok {
		t.Fatal("expected false")
	}
	// all busy
	cands = []Candidate{{ID: "a", Status: "online", ActiveTasks: 1, MaxTasks: 1, AllocatableRAM: 100}}
	if _, ok := Pick(cands, m); ok {
		t.Fatal("expected false")
	}
	// model fits nowhere
	cands = []Candidate{{ID: "a", Status: "online", MaxTasks: 1, AllocatableRAM: 5}}
	if _, ok := Pick(cands, m); ok {
		t.Fatal("expected false")
	}
	// warm beats cold
	cands = []Candidate{
		{ID: "cold", Status: "online", MaxTasks: 1, AllocatableRAM: 100, CPUPercent: 0},
		{ID: "warm", Status: "online", MaxTasks: 1, AllocatableRAM: 100, CPUPercent: 10, LoadedModels: []string{"m"}},
	}
	id, _ := Pick(cands, m)
	if id != "warm" {
		t.Fatalf("got %s", id)
	}
	// lower CPU wins between equals
	cands = []Candidate{
		{ID: "a", Status: "online", MaxTasks: 1, AllocatableRAM: 100, CPUPercent: 50},
		{ID: "b", Status: "online", MaxTasks: 1, AllocatableRAM: 100, CPUPercent: 10},
	}
	id, _ = Pick(cands, m)
	if id != "b" {
		t.Fatalf("got %s", id)
	}
	// negative scores still picked
	cands = []Candidate{{ID: "a", Status: "online", MaxTasks: 1, AllocatableRAM: 100, CPUPercent: 100, ActiveTasks: 10}}
	// active tasks < maxtasks? 10>=1 so busy; adjust
	cands = []Candidate{{ID: "a", Status: "online", ActiveTasks: 0, MaxTasks: 1, AllocatableRAM: 100, CPUPercent: 100}}
	id, ok := Pick(cands, m)
	if !ok || id != "a" {
		t.Fatalf("got %s %v", id, ok)
	}
	// tie break by ID
	cands = []Candidate{
		{ID: "b", Status: "online", MaxTasks: 1, AllocatableRAM: 100, CPUPercent: 10},
		{ID: "a", Status: "online", MaxTasks: 1, AllocatableRAM: 100, CPUPercent: 10},
	}
	id, _ = Pick(cands, m)
	if id != "a" {
		t.Fatalf("tie break got %s", id)
	}
	// PickExcluding
	id, _ = PickExcluding(cands, m, map[string]bool{"a": true})
	if id != "b" {
		t.Fatalf("excluded got %s", id)
	}
}
