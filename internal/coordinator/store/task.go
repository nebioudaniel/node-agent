package store

import (
	"context"
	"errors"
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
	FailTasksOfWorker(ctx context.Context, workerID, reason string) error
	ListRunning(ctx context.Context) ([]Task, error)
}

type MemoryTaskStore struct {
	tasks map[string]Task
}

func NewMemoryTaskStore() *MemoryTaskStore {
	return &MemoryTaskStore{tasks: make(map[string]Task)}
}

func (m *MemoryTaskStore) CreateTask(_ context.Context, t Task) error {
	if _, ok := m.tasks[t.ID]; ok {
		return errors.New("duplicate")
	}
	m.tasks[t.ID] = t
	return nil
}

func (m *MemoryTaskStore) SetTaskStatus(_ context.Context, id, from, to string) error {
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

func (m *MemoryTaskStore) FailTasksOfWorker(_ context.Context, workerID, reason string) error {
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

func (m *MemoryTaskStore) ListRunning(_ context.Context) ([]Task, error) {
	var out []Task
	for _, t := range m.tasks {
		if t.Status == "running" || t.Status == "assigned" {
			out = append(out, t)
		}
	}
	return out, nil
}
