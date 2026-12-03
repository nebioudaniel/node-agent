package runtime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func shaHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// requestRecord captures what the fake download server saw.
type requestRecord struct {
	mu       sync.Mutex
	auth     string
	rangeHdr string
	hitCount int
}

func (r *requestRecord) record(req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hitCount++
	r.auth = req.Header.Get("Authorization")
	r.rangeHdr = req.Header.Get("Range")
}

func (r *requestRecord) snapshot() (auth, rangeHdr string, hits int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.auth, r.rangeHdr, r.hitCount
}

// modelServer serves /v1/models/{name}/download with http.ServeContent so Range
// requests work exactly like the real coordinator.
func modelServer(t *testing.T, content []byte, rec *requestRecord) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models/{name}/download", func(w http.ResponseWriter, r *http.Request) {
		if rec != nil {
			rec.record(r)
		}
		http.ServeContent(w, r, "demo.gguf", time.Unix(1, 0), bytes.NewReader(content))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestDownloadFull(t *testing.T) {
	content := []byte(strings.Repeat("abcdefghij", 200)) // 2000 bytes
	rec := &requestRecord{}
	srv := modelServer(t, content, rec)

	dir := t.TempDir()
	dest := filepath.Join(dir, "demo.gguf")
	if err := Download(context.Background(), srv.Client(), srv.URL+"/v1/models/demo/download", "tok", dest); err != nil {
		t.Fatalf("Download: %v", err)
	}

	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Fatalf("downloaded bytes differ (got %d, want %d)", len(got), len(content))
	}
	if err := VerifySHA256(dest, shaHex(content)); err != nil {
		t.Fatalf("VerifySHA256: %v", err)
	}
	if _, err := os.Stat(dest + ".part"); !os.IsNotExist(err) {
		t.Errorf("partial file still exists after a complete download: %v", err)
	}

	auth, rangeHdr, hits := rec.snapshot()
	if hits != 1 {
		t.Errorf("server hit count = %d, want 1", hits)
	}
	if auth != "Bearer tok" {
		t.Errorf("Authorization = %q, want %q", auth, "Bearer tok")
	}
	if rangeHdr != "" {
		t.Errorf("Range = %q, want empty on a fresh download", rangeHdr)
	}
}

func TestDownloadResumesFromHalf(t *testing.T) {
	content := []byte(strings.Repeat("0123456789", 300)) // 3000 bytes
	const half = 1500
	rec := &requestRecord{}
	srv := modelServer(t, content, rec)

	dir := t.TempDir()
	dest := filepath.Join(dir, "demo.gguf")
	if err := os.WriteFile(dest+".part", content[:half], 0o644); err != nil {
		t.Fatalf("write partial file: %v", err)
	}

	if err := Download(context.Background(), srv.Client(), srv.URL+"/v1/models/demo/download", "tok", dest); err != nil {
		t.Fatalf("Download: %v", err)
	}

	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Fatalf("resumed download differs (got %d, want %d)", len(got), len(content))
	}
	if err := VerifySHA256(dest, shaHex(content)); err != nil {
		t.Fatalf("VerifySHA256: %v", err)
	}
	if _, err := os.Stat(dest + ".part"); !os.IsNotExist(err) {
		t.Errorf("partial file still exists after resume: %v", err)
	}

	_, rangeHdr, _ := rec.snapshot()
	if want := "bytes=1500-"; rangeHdr != want {
		t.Errorf("Range = %q, want %q", rangeHdr, want)
	}
}

func TestDownloadRestartsWhenServerIgnoresRange(t *testing.T) {
	content := []byte(strings.Repeat("restart-me-", 400)) // 4400 bytes

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models/{name}/download", func(w http.ResponseWriter, r *http.Request) {
		// Deliberately ignore Range and return 200 with the whole body.
		w.WriteHeader(http.StatusOK)
		w.Write(content)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	dest := filepath.Join(dir, "demo.gguf")
	if err := os.WriteFile(dest+".part", bytes.Repeat([]byte("x"), 500), 0o644); err != nil {
		t.Fatalf("write stale partial: %v", err)
	}

	if err := Download(context.Background(), srv.Client(), srv.URL+"/v1/models/demo/download", "", dest); err != nil {
		t.Fatalf("Download: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Fatalf("download restart produced %d bytes, want %d", len(got), len(content))
	}
}

func TestVerifySHA256RemovesCorruptFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "demo.gguf")
	original := []byte("the real model bytes")
	corrupt := append([]byte(nil), original...)
	corrupt[0] ^= 0xff
	if err := os.WriteFile(path, corrupt, 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	err := VerifySHA256(path, shaHex(original))
	if err == nil {
		t.Fatal("VerifySHA256 accepted a corrupt file")
	}
	if !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Errorf("error = %q, want it to mention sha256 mismatch", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Errorf("corrupt file was not removed (stat err: %v)", statErr)
	}
}

func TestEnsureSkipsValidFile(t *testing.T) {
	content := []byte(strings.Repeat("already-here", 100))
	rec := &requestRecord{}
	srv := modelServer(t, content, rec)

	dir := t.TempDir()
	dest := filepath.Join(dir, "demo.gguf")
	if err := os.WriteFile(dest, content, 0o644); err != nil {
		t.Fatalf("write existing model: %v", err)
	}

	store := NewStore(dir, srv.URL, "tok", srv.Client())
	path, err := store.Ensure(context.Background(), ModelInfo{
		Name: "demo", File: "demo.gguf", SHA256: shaHex(content), SizeBytes: int64(len(content)),
	})
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if path != dest {
		t.Errorf("Ensure path = %q, want %q", path, dest)
	}
	if _, _, hits := rec.snapshot(); hits != 0 {
		t.Errorf("server hit count = %d, want 0 for an already-valid file", hits)
	}
}

func TestEnsureDownloadsMissingFile(t *testing.T) {
	content := []byte(strings.Repeat("download-me", 120))
	rec := &requestRecord{}
	srv := modelServer(t, content, rec)

	dir := t.TempDir()
	store := NewStore(dir, srv.URL, "tok", srv.Client())
	path, err := store.Ensure(context.Background(), ModelInfo{
		Name: "demo", File: "demo.gguf", SHA256: shaHex(content), SizeBytes: int64(len(content)),
	})
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read result: %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Fatalf("Ensure downloaded wrong bytes")
	}
	if _, _, hits := rec.snapshot(); hits != 1 {
		t.Errorf("server hit count = %d, want 1", hits)
	}
}

func TestEnsureReplacesCorruptFile(t *testing.T) {
	content := []byte(strings.Repeat("fresh", 200))
	rec := &requestRecord{}
	srv := modelServer(t, content, rec)

	dir := t.TempDir()
	dest := filepath.Join(dir, "demo.gguf")
	if err := os.WriteFile(dest, []byte("corrupt"), 0o644); err != nil {
		t.Fatalf("write corrupt model: %v", err)
	}

	store := NewStore(dir, srv.URL, "tok", srv.Client())
	if _, err := store.Ensure(context.Background(), ModelInfo{
		Name: "demo", File: "demo.gguf", SHA256: shaHex(content), SizeBytes: int64(len(content)),
	}); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read result: %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Fatalf("Ensure did not replace the corrupt file")
	}
	if _, _, hits := rec.snapshot(); hits != 1 {
		t.Errorf("server hit count = %d, want 1", hits)
	}
}

func TestEnsureRejectsUnsafeFileName(t *testing.T) {
	store := NewStore(t.TempDir(), "http://example.invalid", "", nil)
	for _, name := range []string{"../demo.gguf", "sub/demo.gguf", `sub\demo.gguf`, "..", ""} {
		if _, err := store.Ensure(context.Background(), ModelInfo{Name: "demo", File: name, SHA256: "x"}); err == nil {
			t.Errorf("Ensure accepted unsafe file name %q", name)
		}
	}
}

func TestDownloadStopsOnContextCancel(t *testing.T) {
	started := make(chan struct{})
	var once sync.Once

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models/{name}/download", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		once.Do(func() { close(started) })
		<-r.Context().Done()
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(context.Background())
	dest := filepath.Join(t.TempDir(), "demo.gguf")
	errCh := make(chan error, 1)
	go func() {
		errCh <- Download(ctx, srv.Client(), srv.URL+"/v1/models/demo/download", "", dest)
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("download never reached the server")
	}
	cancel()

	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("Download returned nil after the context was canceled")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Download did not stop after cancellation")
	}
}

func TestEnsureURLSkipsSecondDownload(t *testing.T) {
	content := []byte(strings.Repeat("twice", 100))
	rec := &requestRecord{}
	srv := modelServer(t, content, rec)

	dir := t.TempDir()
	store := NewStore(dir, srv.URL, "", srv.Client())
	store.Token = func() string { return "dynamic-token" }

	info := ModelInfo{
		Name: "demo", File: "demo.gguf", SHA256: shaHex(content), SizeBytes: int64(len(content)),
	}
	url := srv.URL + "/v1/models/demo/download"

	first, err := store.EnsureURL(context.Background(), info, url)
	if err != nil {
		t.Fatalf("first EnsureURL: %v", err)
	}
	second, err := store.EnsureURL(context.Background(), info, url)
	if err != nil {
		t.Fatalf("second EnsureURL: %v", err)
	}
	if first != second {
		t.Errorf("paths differ: %q then %q", first, second)
	}
	if _, _, hits := rec.snapshot(); hits != 1 {
		t.Errorf("server hit count = %d, want 1 for two EnsureURL calls", hits)
	}
	auth, _, _ := rec.snapshot()
	if auth != "Bearer dynamic-token" {
		t.Errorf("Authorization = %q, want the token from Token()", auth)
	}
}

func TestEnsureURLRejectsOtherHost(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir, "http://coordinator.test:9090", "tok", nil)

	_, err := store.EnsureURL(context.Background(), ModelInfo{
		Name: "demo", File: "demo.gguf", SHA256: strings.Repeat("a", 64),
	}, "http://evil.example/v1/models/demo/download")
	if err == nil {
		t.Fatal("EnsureURL accepted a URL for a different host")
	}
	if !strings.Contains(err.Error(), "does not point at the coordinator") {
		t.Errorf("error = %q, want a coordinator mismatch", err)
	}
}
