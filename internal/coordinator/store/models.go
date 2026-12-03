package store

import (
	"context"
	"errors"
	"sort"
	"sync"
)

// ErrModelNotFound is returned by GetModel when no model has that name.
var ErrModelNotFound = errors.New("model not found")

// Model is the metadata for one downloadable model file. File is a bare file
// name inside the coordinator's models directory; it is never a path. The file
// itself is not stored in the database.
type Model struct {
	Name        string `json:"name"`
	File        string `json:"file"`
	SHA256      string `json:"sha256"`
	SizeBytes   int64  `json:"size_bytes"`
	MinRAMBytes int64  `json:"min_ram_bytes"`
	Context     int    `json:"context"`
}

// ModelStore is the persistence contract for model metadata. Both the
// PostgreSQL store and the in-memory fallback satisfy it.
type ModelStore interface {
	AddModel(ctx context.Context, m Model) error
	GetModel(ctx context.Context, name string) (Model, error)
	ListModels(ctx context.Context) ([]Model, error)
}

// MemoryModelStore is the in-memory ModelStore used when the coordinator runs
// without a database. It is safe for concurrent use.
type MemoryModelStore struct {
	mu     sync.RWMutex
	models map[string]Model
}

var _ ModelStore = (*MemoryModelStore)(nil)

// NewMemoryModelStore returns an empty in-memory model store.
func NewMemoryModelStore() *MemoryModelStore {
	return &MemoryModelStore{models: make(map[string]Model)}
}

// AddModel inserts or replaces a model by name.
func (m *MemoryModelStore) AddModel(_ context.Context, mod Model) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.models[mod.Name] = mod
	return nil
}

// GetModel returns the model with the given name, or ErrModelNotFound.
func (m *MemoryModelStore) GetModel(_ context.Context, name string) (Model, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	mod, ok := m.models[name]
	if !ok {
		return Model{}, ErrModelNotFound
	}
	return mod, nil
}

// ListModels returns all models sorted by name, never nil.
func (m *MemoryModelStore) ListModels(_ context.Context) ([]Model, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Model, 0, len(m.models))
	for _, mod := range m.models {
		out = append(out, mod)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
