package coordinator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"node-agent/internal/coordinator/registry"
	"node-agent/internal/coordinator/store"
)

const modelTestSecret = "model-worker-secret"

// modelEnv is a coordinator wired with one worker and a temp models directory
// containing a single 1000-byte file named tiny.gguf.
type modelEnv struct {
	handler      http.Handler
	adminCookie  *http.Cookie
	workerSecret string
	dir          string
	content      []byte
	sha          string
}

func newModelEnv(t *testing.T) *modelEnv {
	t.Helper()

	dir := t.TempDir()
	content := []byte(strings.Repeat("0123456789", 100)) // exactly 1000 bytes
	if err := os.WriteFile(filepath.Join(dir, "tiny.gguf"), content, 0o644); err != nil {
		t.Fatalf("write model file: %v", err)
	}
	sum := sha256.Sum256(content)

	users, sessions, cookie := newTestAuth(t)
	reg := registry.New(nil)
	if err := reg.Register("wrk_test", "host-a", "darwin", "amd64", "", 4, 8_000_000_000, nil,
		hexHash(modelTestSecret)); err != nil {
		t.Fatalf("register worker: %v", err)
	}

	h := NewHandlerWithModels(reg, NewTokenStore(nil), users, sessions,
		NewModelService(store.NewMemoryModelStore(), dir))

	return &modelEnv{
		handler:      h,
		adminCookie:  cookie,
		workerSecret: modelTestSecret,
		dir:          dir,
		content:      content,
		sha:          hex.EncodeToString(sum[:]),
	}
}

func (e *modelEnv) addBody(size int64) string {
	return fmt.Sprintf(`{"name":"tiny","file":"tiny.gguf","sha256":%q,"size_bytes":%d,"min_ram_bytes":1000000000,"context":4096}`,
		e.sha, size)
}

// request performs a request with either the admin cookie or the worker secret.
func (e *modelEnv) request(method, path, body string, auth string) *httptest.ResponseRecorder {
	var reader *strings.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	var req *http.Request
	if reader == nil {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, reader)
	}
	switch auth {
	case "admin":
		req.AddCookie(e.adminCookie)
	case "worker":
		req.Header.Set("Authorization", "Bearer "+e.workerSecret)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func TestAddModelAndList(t *testing.T) {
	e := newModelEnv(t)

	rec := e.request(http.MethodPost, "/v1/models", e.addBody(int64(len(e.content))), "admin")
	if rec.Code != http.StatusCreated {
		t.Fatalf("add model status = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
	}
	var added store.Model
	if err := json.NewDecoder(rec.Body).Decode(&added); err != nil {
		t.Fatalf("decode add response: %v", err)
	}
	if added.Name != "tiny" || added.File != "tiny.gguf" || added.SHA256 != e.sha {
		t.Errorf("added model = %+v, want name/file/sha of tiny.gguf", added)
	}

	for _, auth := range []string{"admin", "worker"} {
		rec := e.request(http.MethodGet, "/v1/models", "", auth)
		if rec.Code != http.StatusOK {
			t.Fatalf("list with %s auth = %d, want 200 (body: %s)", auth, rec.Code, rec.Body.String())
		}
		var models []store.Model
		if err := json.NewDecoder(rec.Body).Decode(&models); err != nil {
			t.Fatalf("decode list: %v", err)
		}
		if len(models) != 1 || models[0].Name != "tiny" {
			t.Errorf("list with %s auth = %+v, want one tiny model", auth, models)
		}
	}

	if rec := e.request(http.MethodGet, "/v1/models", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("list with no auth = %d, want 401", rec.Code)
	}
}

func TestAddModelValidation(t *testing.T) {
	e := newModelEnv(t)
	size := int64(len(e.content))

	tests := []struct {
		name string
		body string
	}{
		{"size mismatch",
			e.addBody(size + 1)},
		{"missing file",
			fmt.Sprintf(`{"name":"gone","file":"gone.gguf","sha256":%q,"size_bytes":%d}`, e.sha, size)},
		{"path traversal parent",
			fmt.Sprintf(`{"name":"x","file":"../tiny.gguf","sha256":%q,"size_bytes":%d}`, e.sha, size)},
		{"path traversal nested",
			fmt.Sprintf(`{"name":"x","file":"sub/tiny.gguf","sha256":%q,"size_bytes":%d}`, e.sha, size)},
		{"path traversal backslash",
			fmt.Sprintf(`{"name":"x","file":"sub\\tiny.gguf","sha256":%q,"size_bytes":%d}`, e.sha, size)},
		{"path traversal dotdot",
			fmt.Sprintf(`{"name":"x","file":"..","sha256":%q,"size_bytes":%d}`, e.sha, size)},
		{"absolute path",
			fmt.Sprintf(`{"name":"x","file":"/etc/passwd","sha256":%q,"size_bytes":%d}`, e.sha, size)},
		{"missing sha",
			fmt.Sprintf(`{"name":"tiny","file":"tiny.gguf","size_bytes":%d}`, size)},
		{"missing name",
			fmt.Sprintf(`{"file":"tiny.gguf","sha256":%q,"size_bytes":%d}`, e.sha, size)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := e.request(http.MethodPost, "/v1/models", tc.body, "admin")
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body: %s)", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestAddModelRequiresAdmin(t *testing.T) {
	e := newModelEnv(t)
	for _, auth := range []string{"worker", ""} {
		rec := e.request(http.MethodPost, "/v1/models", e.addBody(int64(len(e.content))), auth)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("add model with %q auth = %d, want 401", auth, rec.Code)
		}
	}
}

func TestDownloadModel(t *testing.T) {
	e := newModelEnv(t)
	if rec := e.request(http.MethodPost, "/v1/models", e.addBody(int64(len(e.content))), "admin"); rec.Code != http.StatusCreated {
		t.Fatalf("setup add model = %d (body: %s)", rec.Code, rec.Body.String())
	}

	// Full download.
	rec := e.request(http.MethodGet, "/v1/models/tiny/download", "", "worker")
	if rec.Code != http.StatusOK {
		t.Fatalf("download = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if got := rec.Body.Bytes(); string(got) != string(e.content) {
		t.Errorf("download body length = %d, want %d", len(got), len(e.content))
	}
	if cl := rec.Header().Get("Content-Length"); cl != "1000" {
		t.Errorf("Content-Length = %q, want 1000", cl)
	}
	if ar := rec.Header().Get("Accept-Ranges"); ar != "bytes" {
		t.Errorf("Accept-Ranges = %q, want bytes", ar)
	}

	// HEAD advertises length and range support without a body.
	head := e.request(http.MethodHead, "/v1/models/tiny/download", "", "worker")
	if head.Code != http.StatusOK {
		t.Fatalf("HEAD = %d, want 200", head.Code)
	}
	if cl := head.Header().Get("Content-Length"); cl != "1000" {
		t.Errorf("HEAD Content-Length = %q, want 1000", cl)
	}
	if ar := head.Header().Get("Accept-Ranges"); ar != "bytes" {
		t.Errorf("HEAD Accept-Ranges = %q, want bytes", ar)
	}
	if head.Body.Len() != 0 {
		t.Errorf("HEAD body length = %d, want 0", head.Body.Len())
	}

	// Range returns exactly 100 bytes and 206.
	req := httptest.NewRequest(http.MethodGet, "/v1/models/tiny/download", nil)
	req.Header.Set("Authorization", "Bearer "+e.workerSecret)
	req.Header.Set("Range", "bytes=0-99")
	rangeRec := httptest.NewRecorder()
	e.handler.ServeHTTP(rangeRec, req)
	if rangeRec.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d, want 206 (body: %s)", rangeRec.Code, rangeRec.Body.String())
	}
	if got := rangeRec.Body.Len(); got != 100 {
		t.Errorf("range body length = %d, want 100", got)
	}
	if got := rangeRec.Body.String(); got != string(e.content[:100]) {
		t.Errorf("range body = %q, want first 100 bytes", got)
	}
	if cr := rangeRec.Header().Get("Content-Range"); cr != "bytes 0-99/1000" {
		t.Errorf("Content-Range = %q, want bytes 0-99/1000", cr)
	}

	// Unknown model -> 404.
	if rec := e.request(http.MethodGet, "/v1/models/nope/download", "", "worker"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown model = %d, want 404", rec.Code)
	}

	// No auth, or admin-only auth, cannot download.
	for _, auth := range []string{"", "admin"} {
		if rec := e.request(http.MethodGet, "/v1/models/tiny/download", "", auth); rec.Code != http.StatusUnauthorized {
			t.Errorf("download with %q auth = %d, want 401", auth, rec.Code)
		}
	}
}
