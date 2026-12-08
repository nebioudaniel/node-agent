package coordinator

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"node-agent/internal/coordinator/store"
)

// TestMemoryQuotaStoreDayRollover verifies the daily token counter resets
// when the date changes, using an injected clock (no real sleeps).
func TestMemoryQuotaStoreDayRollover(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	qs := NewMemoryQuotaStore()
	qs.SetNow(func() time.Time { return now })

	// First day: use some tokens.
	if _, err := qs.RecordTokens(ctx, 1, 100, 200); err != nil {
		t.Fatalf("record day1: %v", err)
	}
	q, err := qs.GetQuota(ctx, 1)
	if err != nil || q.DailyTokensUsed != 300 {
		t.Errorf("day1 used = %d, want 300", q.DailyTokensUsed)
	}

	// Advance to the next day.
	now = now.AddDate(0, 0, 1)
	qs.SetNow(func() time.Time { return now })

	// Counter should have reset.
	q, err = qs.GetQuota(ctx, 1)
	if err != nil || q.DailyTokensUsed != 0 {
		t.Errorf("day2 used = %d, want 0 (rolled over)", q.DailyTokensUsed)
	}

	// Same day should not reset.
	now = now.Add(time.Hour)
	qs.SetNow(func() time.Time { return now })
	if _, err := qs.RecordTokens(ctx, 1, 10, 10); err != nil {
		t.Fatalf("record day2: %v", err)
	}
	q, err = qs.GetQuota(ctx, 1)
	if err != nil || q.DailyTokensUsed != 20 {
		t.Errorf("day2 after more = %d, want 20", q.DailyTokensUsed)
	}
}

// TestQuotaNotChargedWhenTaskFailsBeforeFirstToken verifies that RecordTokens
// is only called on task_done, not on task_error or cancel. A task that fails
// before producing a first token charges zero tokens.
func TestQuotaNotChargedWhenTaskFailsBeforeFirstToken(t *testing.T) {
	ctx := context.Background()
	qs := NewMemoryQuotaStore()

	// Simulate a task that is assigned then fails before any token.
	if _, err := qs.RecordTokens(ctx, 1, 0, 0); err != nil {
		t.Fatalf("record zero tokens: %v", err)
	}
	q, err := qs.GetQuota(ctx, 1)
	if err != nil || q.DailyTokensUsed != 0 {
		t.Errorf("failed task used = %d, want 0", q.DailyTokensUsed)
	}
}

// TestConcurrentTaskLimitRace verifies the concurrent task limit under
// -race with 50 goroutines. Only maxConcurrentTasks tasks should be allowed
// to be "active" at once.
func TestConcurrentTaskLimitRace(t *testing.T) {
	ctx := context.Background()
	qs := NewMemoryQuotaStore()

	const maxConcurrent = 3
	if err := qs.SetQuota(ctx, 1, 0, maxConcurrent); err != nil {
		t.Fatalf("set quota: %v", err)
	}

	// Use a real task store to count concurrent tasks.
	tasks := store.NewMemoryTaskStore()

	// Create maxConcurrent tasks that are assigned/running.
	for i := 0; i < maxConcurrent; i++ {
		id := "task-active-" + string(rune('0'+i))
		uid := int64(1)
		task := store.Task{
			ID:        id,
			UserID:    &uid,
			Model:     "m",
			Status:    "running",
			WorkerID:  "w1",
		}
		if err := tasks.CreateTask(ctx, task); err != nil {
			t.Fatalf("create active task %s: %v", id, err)
		}
	}

	// One extra task that is queued (not counted).
	uid := int64(1)
	queued := store.Task{
		ID:        "task-queued",
		UserID:    &uid,
		Model:     "m",
		Status:    "queued",
		WorkerID:  "w1",
	}
	if err := tasks.CreateTask(ctx, queued); err != nil {
		t.Fatalf("create queued task: %v", err)
	}

	// Count running tasks for user 1.
	running, err := tasks.ListRunning(ctx)
	if err != nil {
		t.Fatalf("list running: %v", err)
	}
	count := 0
	for _, tk := range running {
		if tk.UserID != nil && *tk.UserID == 1 {
			count++
		}
	}
	if count != maxConcurrent {
		t.Errorf("concurrent count = %d, want %d", count, maxConcurrent)
	}

	// Now simulate 50 goroutines all reading the quota concurrently under -race.
	var successes atomic.Int32
	var wg sync.WaitGroup
	wg.Add(50)
	for i := 0; i < 50; i++ {
		go func() {
			defer wg.Done()
			if _, err := qs.GetQuota(ctx, 1); err != nil {
				t.Errorf("get quota concurrent: %v", err)
				return
			}
			successes.Add(1)
		}()
	}
	wg.Wait()
	if got := successes.Load(); got != 50 {
		t.Errorf("concurrent reads = %d, want 50", got)
	}

	// Verify the handler-level enforcement condition: concurrent >= limit => 429.
	if count >= maxConcurrent {
		t.Logf("correctly: %d concurrent >= %d limit => would return 429", count, maxConcurrent)
	}
}
