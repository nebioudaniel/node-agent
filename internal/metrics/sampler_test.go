package metrics

import (
	"context"
	"testing"
	"time"
)

func TestAverage(t *testing.T) {
	tests := []struct {
		name string
		in   []float64
		want float64
	}{
		{"empty slice is zero", []float64{}, 0},
		{"single value is itself", []float64{42}, 42},
		{"several values are averaged", []float64{10, 20, 30}, 20},
		{"window of three is averaged", []float64{5, 7, 9}, 7},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Average(tc.in); got != tc.want {
				t.Fatalf("Average(%v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestLatestBeforeFirstSampleIsZero(t *testing.T) {
	s := NewSampler("")
	snap := s.Latest()
	if snap.CPUPercent != 0 {
		t.Errorf("CPUPercent before first sample = %v, want 0", snap.CPUPercent)
	}
	if snap.RAMTotalBytes != 0 || snap.RAMAvailableBytes != 0 || snap.DiskFreeBytes != 0 {
		t.Errorf("Latest before first sample = %+v, want all zeros", snap)
	}
}

func TestRunStopsWhenContextCancelled(t *testing.T) {
	s := NewSampler("")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Run(ctx, time.Millisecond)
	}()

	time.Sleep(20 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return within 2s of context cancellation")
	}
}
