package coordinator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"node-agent/internal/coordinator/store"
)

// ErrInvalidModel marks a model request that failed validation: a bad name or
// file, a path traversal attempt, a missing file, or a size mismatch. Handlers
// map it to 400.
var ErrInvalidModel = errors.New("invalid model")

// ModelService owns model metadata and the directory that holds the actual
// files. It validates file names before touching the filesystem, so a request
// can never escape the models directory.
type ModelService struct {
	store store.ModelStore
	dir   string
}

// NewModelService builds a service over st and dir. An empty dir means
// "./models".
func NewModelService(st store.ModelStore, dir string) *ModelService {
	if dir == "" {
		dir = "./models"
	}
	return &ModelService{store: st, dir: dir}
}

// Add validates a model, checks that its file exists in the models directory
// with exactly the declared size, then stores the metadata. Model names and
// sizes are never trusted for path construction.
func (m *ModelService) Add(ctx context.Context, mod store.Model) (store.Model, error) {
	mod.Name = strings.TrimSpace(mod.Name)
	mod.File = strings.TrimSpace(mod.File)
	mod.SHA256 = strings.TrimSpace(mod.SHA256)

	if mod.Name == "" {
		return store.Model{}, fmt.Errorf("%w: name is required", ErrInvalidModel)
	}
	if mod.SHA256 == "" {
		return store.Model{}, fmt.Errorf("%w: sha256 is required", ErrInvalidModel)
	}
	if mod.SizeBytes < 0 {
		return store.Model{}, fmt.Errorf("%w: size_bytes must be >= 0", ErrInvalidModel)
	}
	if mod.MinRAMBytes < 0 {
		return store.Model{}, fmt.Errorf("%w: min_ram_bytes must be >= 0", ErrInvalidModel)
	}
	if err := validateModelFile(mod.File); err != nil {
		return store.Model{}, err
	}

	path := filepath.Join(m.dir, mod.File)
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return store.Model{}, fmt.Errorf("%w: file %q not found in models dir", ErrInvalidModel, mod.File)
		}
		return store.Model{}, fmt.Errorf("stat model file: %w", err)
	}
	if info.IsDir() {
		return store.Model{}, fmt.Errorf("%w: %q is a directory", ErrInvalidModel, mod.File)
	}
	if info.Size() != mod.SizeBytes {
		return store.Model{}, fmt.Errorf("%w: size mismatch for %q: on disk %d, declared %d",
			ErrInvalidModel, mod.File, info.Size(), mod.SizeBytes)
	}

	if err := m.store.AddModel(ctx, mod); err != nil {
		return store.Model{}, err
	}
	return mod, nil
}

// List returns metadata for every known model.
func (m *ModelService) List(ctx context.Context) ([]store.Model, error) {
	return m.store.ListModels(ctx)
}

// Get returns metadata for one model, or store.ErrModelNotFound.
func (m *ModelService) Get(ctx context.Context, name string) (store.Model, error) {
	return m.store.GetModel(ctx, name)
}

// Open opens a model's file for serving. The stored file name is validated
// again so a bad database row cannot escape the models directory.
func (m *ModelService) Open(mod store.Model) (*os.File, os.FileInfo, error) {
	if err := validateModelFile(mod.File); err != nil {
		return nil, nil, err
	}
	f, err := os.Open(filepath.Join(m.dir, mod.File))
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

// validateModelFile accepts only a bare file name. It rejects empty names,
// absolute paths, any path separator, and any ".." sequence.
func validateModelFile(name string) error {
	if name == "" {
		return fmt.Errorf("%w: file is required", ErrInvalidModel)
	}
	if filepath.IsAbs(name) {
		return fmt.Errorf("%w: file must be relative", ErrInvalidModel)
	}
	if strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("%w: file must not contain path separators", ErrInvalidModel)
	}
	if strings.Contains(name, "..") {
		return fmt.Errorf("%w: file must not contain \"..\"", ErrInvalidModel)
	}
	if name == "." {
		return fmt.Errorf("%w: invalid file name", ErrInvalidModel)
	}
	if filepath.Base(name) != name {
		return fmt.Errorf("%w: file must be a bare name", ErrInvalidModel)
	}
	return nil
}
