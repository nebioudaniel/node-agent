package store

import (
	"context"
	"testing"
)

func TestCanTransition(t *testing.T) {
	cases := []struct{ from, to string; ok bool }{
		{"queued", "assigned", true},
		{"assigned", "running", true},
		{"running", "done", true},
		{"running", "failed", true},
		{"queued", "cancelled", true},
		{"done", "running", false},
		{"failed", "done", false},
	}
	for _, c := range cases {
		if CanTransition(c.from, c.to) != c.ok {
			t.Errorf("%s->%s", c.from, c.to)
		}
	}
}

func TestMemoryTaskStoreConflict(t *testing.T) {
	s := NewMemoryTaskStore()
	_ = s.CreateTask(context.Background(), Task{ID: "t1", Model: "m", Status: "queued"})
	if err := s.SetTaskStatus(context.Background(), "t1", "queued", "assigned"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTaskStatus(context.Background(), "t1", "queued", "running"); err == nil {
		t.Fatal("expected conflict")
	}
}
