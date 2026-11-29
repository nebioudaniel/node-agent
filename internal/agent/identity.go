package agent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// Identity is the agent's persisted worker identity. It is stored as JSON
// in identity.json inside the data directory.
type Identity struct {
	WorkerID string `json:"worker_id"`
	Secret   string `json:"secret"`
}

// ErrNoIdentity is returned by LoadIdentity when no identity file exists.
var ErrNoIdentity = errors.New("no saved identity")

// LoadIdentity reads the identity from dir/identity.json.
// Missing file -> ErrNoIdentity. Corrupt JSON -> a different error.
func LoadIdentity(dir string) (*Identity, error) {
	data, err := os.ReadFile(identityFilePath(dir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNoIdentity
		}
		return nil, err
	}
	var id Identity
	if err := json.Unmarshal(data, &id); err != nil {
		return nil, err
	}
	return &id, nil
}

// SaveIdentity writes id to dir/identity.json atomically (temp + rename),
// creating dir with mode 0700 if needed, final file mode 0600.
func SaveIdentity(dir string, id Identity) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}

	data, err := json.Marshal(id)
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, "tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()

	cleanup := func() { _ = os.Remove(tmpName) }

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, identityFilePath(dir)); err != nil {
		cleanup()
		return err
	}
	return nil
}

// DeleteIdentity removes dir/identity.json. Missing file is NOT an error.
func DeleteIdentity(dir string) error {
	err := os.Remove(identityFilePath(dir))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// identityFilePath returns the path to the identity file inside dir.
func identityFilePath(dir string) string {
	return filepath.Join(dir, "identity.json")
}
