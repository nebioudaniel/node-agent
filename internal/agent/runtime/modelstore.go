// Package runtime manages the model files and the llama-server process on an
// agent. It is separate from internal/agent (identity, backoff, heartbeats) so
// the download and process logic can be tested without a coordinator.
package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"strings"
)

// ModelInfo is what the agent needs to obtain and verify one model.
type ModelInfo struct {
	Name      string `json:"name"`
	File      string `json:"file"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

// Store owns a directory of model files and downloads missing or corrupt files
// from the coordinator. The zero value is not usable: set Dir and BaseURL.
type Store struct {
	// Dir is where model files are written. It is created on demand.
	Dir string
	// BaseURL is the coordinator root, e.g. "http://localhost:9090".
	BaseURL string
	// AuthToken is the worker secret sent as a Bearer token. Token, when set,
	// supersedes it; the agent uses Token because the secret only exists after
	// registration.
	AuthToken string
	// Token returns the current worker secret. It is called for each download
	// so a token that changes (re-registration) is picked up without rebuilding
	// the store.
	Token func() string
	// Client is optional; http.DefaultClient is used when nil.
	Client *http.Client
}

// NewStore builds a model store for dir and coordinator baseURL.
func NewStore(dir, baseURL, authToken string, client *http.Client) *Store {
	if client == nil {
		client = http.DefaultClient
	}
	return &Store{Dir: dir, BaseURL: baseURL, AuthToken: authToken, Client: client}
}

// Ensure returns the local path of a valid model file, downloading it only when
// it is missing or fails its checksum. A corrupted local file is removed by
// VerifySHA256 and replaced.
func (s *Store) Ensure(ctx context.Context, m ModelInfo) (string, error) {
	if strings.TrimSpace(s.BaseURL) == "" {
		return "", errors.New("model store base URL is empty")
	}
	downloadURL := strings.TrimRight(s.BaseURL, "/") +
		"/v1/models/" + neturl.PathEscape(m.Name) + "/download"
	return s.EnsureURL(ctx, m, downloadURL)
}

// EnsureURL is Ensure with an explicit download URL. The command channel
// supplies the URL, so it is validated against BaseURL again here: a bug in the
// caller must not turn the agent into a downloader for an arbitrary host.
func (s *Store) EnsureURL(ctx context.Context, m ModelInfo, rawURL string) (string, error) {
	if err := validateFileName(m.File); err != nil {
		return "", err
	}
	if s.Dir == "" {
		return "", errors.New("model store directory is empty")
	}
	if err := s.validateCoordinatorURL(rawURL); err != nil {
		return "", err
	}
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return "", fmt.Errorf("create model directory: %w", err)
	}

	path := filepath.Join(s.Dir, m.File)

	if fi, err := os.Stat(path); err == nil {
		if fi.IsDir() {
			return "", fmt.Errorf("model path %s is a directory", path)
		}
		if err := VerifySHA256(path, m.SHA256); err == nil {
			return path, nil
		}
		// VerifySHA256 removed the mismatching file; fall through and download.
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("stat model: %w", err)
	}

	if err := Download(ctx, s.Client, rawURL, s.bearerToken(), path); err != nil {
		return "", err
	}
	if err := VerifySHA256(path, m.SHA256); err != nil {
		return "", err
	}
	return path, nil
}

// bearerToken returns the token for the next download request.
func (s *Store) bearerToken() string {
	if s.Token != nil {
		return s.Token()
	}
	return s.AuthToken
}

// validateCoordinatorURL checks that rawURL uses the same scheme and host as
// BaseURL. BaseURL is optional only for stores that never download.
func (s *Store) validateCoordinatorURL(rawURL string) error {
	if strings.TrimSpace(s.BaseURL) == "" {
		return nil
	}
	base, err := neturl.Parse(s.BaseURL)
	if err != nil {
		return fmt.Errorf("parse model store base URL: %w", err)
	}
	u, err := neturl.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("parse model URL: %w", err)
	}
	if !strings.EqualFold(u.Scheme, base.Scheme) || !strings.EqualFold(u.Host, base.Host) {
		return fmt.Errorf("model URL %q does not point at the coordinator %s://%s", rawURL, base.Scheme, base.Host)
	}
	return nil
}

// Download fetches rawURL into dest. Bytes are written to dest+".part" first and
// the file is renamed to dest only after a complete transfer. If the .part file
// already exists, Download asks the server to resume with
// "Range: bytes=<size>-". A server that ignores Range and returns 200 causes the
// partial file to be truncated and restarted.
func Download(ctx context.Context, client *http.Client, rawURL, authToken, dest string) error {
	if client == nil {
		client = http.DefaultClient
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Errorf("create download directory: %w", err)
	}

	part := dest + ".part"
	var offset int64
	if fi, err := os.Stat(part); err == nil {
		offset = fi.Size()
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat partial download: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return fmt.Errorf("build download request: %w", err)
	}
	if authToken != "" {
		req.Header.Set("Authorization", "Bearer "+authToken)
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", rawURL, err)
	}
	defer resp.Body.Close()

	// appendFrom is where writing starts. A 200 means the server ignored our
	// Range header, so any existing partial bytes are discarded.
	appendFrom := offset
	switch resp.StatusCode {
	case http.StatusOK:
		appendFrom = 0
	case http.StatusPartialContent:
		if offset == 0 {
			appendFrom = 0
		}
	case http.StatusRequestedRangeNotSatisfiable:
		// The partial file may already hold every byte. Promote it and let the
		// checksum decide; a mismatch is deleted by VerifySHA256.
		if offset > 0 {
			if err := os.Rename(part, dest); err != nil {
				return fmt.Errorf("finish resumed download: %w", err)
			}
			return nil
		}
		return fmt.Errorf("download %s: server rejected resume at byte %d", rawURL, offset)
	default:
		return fmt.Errorf("download %s: unexpected status %s", rawURL, resp.Status)
	}

	f, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open partial download: %w", err)
	}
	if appendFrom == 0 {
		if err := f.Truncate(0); err != nil {
			f.Close()
			return fmt.Errorf("truncate partial download: %w", err)
		}
	}
	if _, err := f.Seek(appendFrom, io.SeekStart); err != nil {
		f.Close()
		return fmt.Errorf("seek partial download: %w", err)
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return fmt.Errorf("write partial download: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close partial download: %w", err)
	}
	if err := os.Rename(part, dest); err != nil {
		return fmt.Errorf("finish download: %w", err)
	}
	return nil
}

// VerifySHA256 streams path through SHA-256 and compares the hex digest with
// want. It never reads the whole file into memory. On a mismatch it removes the
// file and returns a clear error, so a caller can safely re-download.
func VerifySHA256(path, want string) error {
	want = strings.TrimSpace(want)
	if want == "" {
		return errors.New("expected sha256 is empty")
	}

	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open %s for checksum: %w", path, err)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		f.Close()
		return fmt.Errorf("hash %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s after checksum: %w", path, err)
	}

	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, want) {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("sha256 mismatch for %s (got %s, want %s) and remove failed: %w", path, got, want, err)
		}
		return fmt.Errorf("sha256 mismatch for %s: got %s, want %s", path, got, want)
	}
	return nil
}

// validateFileName accepts only a bare file name inside the store directory.
func validateFileName(name string) error {
	if name == "" {
		return errors.New("model file name is empty")
	}
	if filepath.IsAbs(name) {
		return fmt.Errorf("unsafe model file name %q: must be relative", name)
	}
	if strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("unsafe model file name %q: must not contain path separators", name)
	}
	if strings.Contains(name, "..") {
		return fmt.Errorf("unsafe model file name %q: must not contain \"..\"", name)
	}
	if name == "." || filepath.Base(name) != name {
		return fmt.Errorf("unsafe model file name %q", name)
	}
	return nil
}
