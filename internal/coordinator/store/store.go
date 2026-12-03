// Package store defines durable persistence for the coordinator. The registry
// and token store depend on small behavior interfaces; this package supplies
// the PostgreSQL implementation.
package store

import (
	"context"
	"errors"
	"time"

	"node-agent/internal/coordinator/registry"
)

// ErrTokenInvalid is returned by ConsumeToken when the token is unknown,
// expired, or already at its use limit. Callers map it to their own generic
// token error so API responses do not reveal which case occurred.
var ErrTokenInvalid = errors.New("invalid join token")

// Store is the durable storage contract. It is a boundary: registry and token
// logic must not import pgx or contain SQL. Model metadata is part of the same
// contract; the in-memory fallback implements only ModelStore.
type Store interface {
	ModelStore

	SaveWorker(ctx context.Context, worker registry.Worker) error
	LoadWorkers(ctx context.Context) ([]registry.Worker, error)
	TouchLastSeen(ctx context.Context, seen map[string]time.Time) error

	CreateToken(ctx context.Context, hash []byte, expires time.Time, maxUses int, labels map[string]string) error
	ConsumeToken(ctx context.Context, hash []byte) (labels map[string]string, err error)

	CreateTask(ctx context.Context, t Task) error
	SetTaskStatus(ctx context.Context, id, from, to string) error
	FailTasksOfWorker(ctx context.Context, workerID, reason string) error
	ListRunning(ctx context.Context) ([]Task, error)
}
