package store

import (
	"context"
	"errors"
	"sync"
	"time"
)

type Task struct {
	ID               string
	UserID           *int64
	Model            string
	Status           string
	WorkerID         string
	CreatedAt        time.Time
	StartedAt        *time.Time
	FinishedAt       *time.Time
	Error            string
	PromptTokens     int
	CompletionTokens int
}

var ErrTaskConflict = errors.New("task status conflict")
var ErrTaskNotFound = errors.New("task not found")

func CanTransition(from, to string) bool {
	switch from {
	case "queued":
		return to == "assigned" || to == "cancelled" || to == "failed"
	case "assigned":
		return to == "running" || to == "cancelled" || to == "failed"
	case "running":
		return to == "done" || to == "failed" || to == "cancelled"
	}
	return false
}

type TaskStore interface {
	CreateTask(ctx context.Context, t Task) error
	SetTaskStatus(ctx context.Context, id, from, to string) error
	// SetTaskWorker records a retry assignment on an existing assigned task.
	SetTaskWorker(ctx context.Context, id, workerID string) error
	// SetTaskResult marks running -> done and stores token counts.
	SetTaskResult(ctx context.Context, id string, promptTokens, completionTokens int) error
	FailTasksOfWorker(ctx context.Context, workerID, reason string) error
	// FailRunningTasksOfWorker fails only tasks that already started. Tasks
	// still assigned are retried by the chat handler instead.
	FailRunningTasksOfWorker(ctx context.Context, workerID, reason string) error
	ListRunning(ctx context.Context) ([]Task, error)
	GetTask(ctx context.Context, id string) (Task, error)
}

type MemoryTaskStore struct {
	mu    sync.RWMutex
	tasks map[string]Task
}

func NewMemoryTaskStore() *MemoryTaskStore {
	return &MemoryTaskStore{tasks: make(map[string]Task)}
}

func (m *MemoryTaskStore) CreateTask(_ context.Context, t Task) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.tasks[t.ID]; ok {
		return errors.New("duplicate")
	}
	m.tasks[t.ID] = t
	return nil
}

func (m *MemoryTaskStore) SetTaskStatus(_ context.Context, id, from, to string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[id]
	if !ok {
		return errors.New("not found")
	}
	if t.Status != from {
		return ErrTaskConflict
	}
	if !CanTransition(from, to) {
		return ErrTaskConflict
	}
	t.Status = to
	now := time.Now()
	if to == "running" {
		t.StartedAt = &now
	}
	if to == "done" || to == "failed" || to == "cancelled" {
		t.FinishedAt = &now
	}
	m.tasks[id] = t
	return nil
}

func (m *MemoryTaskStore) SetTaskWorker(_ context.Context, id, workerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[id]
	if !ok {
		return errors.New("not found")
	}
	t.WorkerID = workerID
	m.tasks[id] = t
	return nil
}

func (m *MemoryTaskStore) SetTaskResult(_ context.Context, id string, promptTokens, completionTokens int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[id]
	if !ok {
		return errors.New("not found")
	}
	if t.Status != "running" || !CanTransition("running", "done") {
		return ErrTaskConflict
	}
	t.Status = "done"
	t.PromptTokens = promptTokens
	t.CompletionTokens = completionTokens
	now := time.Now()
	t.FinishedAt = &now
	m.tasks[id] = t
	return nil
}

func (m *MemoryTaskStore) FailTasksOfWorker(_ context.Context, workerID, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, t := range m.tasks {
		if t.WorkerID == workerID && (t.Status == "assigned" || t.Status == "running") {
			t.Status = "failed"
			t.Error = reason
			now := time.Now()
			t.FinishedAt = &now
			m.tasks[id] = t
		}
	}
	return nil
}

// Task returns a copy of one stored task. It is primarily useful for tests and
// diagnostics; TaskStore deliberately does not expose it.
func (m *MemoryTaskStore) Task(id string) (Task, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.tasks[id]
	return t, ok
}

func (m *MemoryTaskStore) FailRunningTasksOfWorker(_ context.Context, workerID, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, t := range m.tasks {
		if t.WorkerID == workerID && t.Status == "running" {
			t.Status = "failed"
			t.Error = reason
			now := time.Now()
			t.FinishedAt = &now
			m.tasks[id] = t
		}
	}
	return nil
}

func (m *MemoryTaskStore) GetTask(_ context.Context, id string) (Task, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.tasks[id]
	if !ok {
		return Task{}, ErrTaskNotFound
	}
	return t, nil
}

func (m *MemoryTaskStore) ListRunning(_ context.Context) ([]Task, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Task
	for _, t := range m.tasks {
		if t.Status == "running" || t.Status == "assigned" {
			out = append(out, t)
		}
	}
	return out, nil
}
