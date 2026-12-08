package coordinator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"node-agent/internal/api"
	"node-agent/internal/coordinator/registry"
	"node-agent/internal/coordinator/store"
)

const loadTestSecret = "load-test-worker-secret"

// loadEnv is a coordinator with one registered worker, one command connection,
// and one model file. The clock is controllable so tests can age a worker out.
type loadEnv struct {
	reg     *registry.Registry
	gw      *Gateway
	ws      *fakeWS
	handler http.Handler
	cookie  *http.Cookie
	sha     string
	size    int64
	setNow  func(time.Time)
}

func newLoadEnv(t *testing.T) *loadEnv {
	t.Helper()

	dir := t.TempDir()
	content := []byte(strings.Repeat("model-bytes", 256)) // 2816 bytes
	if err := os.WriteFile(filepath.Join(dir, "tiny.gguf"), content, 0o644); err != nil {
		t.Fatalf("write model file: %v", err)
	}
	sum := sha256.Sum256(content)

	now := time.Now()
	clock := func() time.Time { return now }
	reg := registry.New(clock)
	if err := reg.Register("wrk_load", "host-load", "darwin", "arm64", "cpu", 4,
		8_000_000_000, nil, registry.HashSecret(loadTestSecret)); err != nil {
		t.Fatalf("register worker: %v", err)
	}
	reg.RecordHeartbeat("wrk_load", api.Heartbeat{
		WorkerID:          "wrk_load",
		RAMTotalBytes:     8_000_000_000,
		RAMAvailableBytes: 7_000_000_000,
	})

	models := NewModelService(store.NewMemoryModelStore(), dir)
	sha := hex.EncodeToString(sum[:])
	if _, err := models.Add(context.Background(), store.Model{
		Name:        "tiny",
		File:        "tiny.gguf",
		SHA256:      sha,
		SizeBytes:   int64(len(content)),
		MinRAMBytes: 1_000_000_000,
		Context:     4096,
	}); err != nil {
		t.Fatalf("add model: %v", err)
	}

	users, sessions, cookie := newTestAuth(t)
	gw := NewGateway(nil)
	gw.pingFor = time.Hour
	ws := newFakeWS()
	gw.Attach("wrk_load", ws)

	h := NewHandlerWithGateway(reg, NewTokenStore(nil), users, sessions, models, gw,
		WithPublicURL("http://coordinator.test"))

	return &loadEnv{
		reg:     reg,
		gw:      gw,
		ws:      ws,
		handler: h,
		cookie:  cookie,
		sha:     sha,
		size:    int64(len(content)),
		setNow:  func(t time.Time) { now = t },
	}
}

func (e *loadEnv) post(t *testing.T, workerID, body string, withCookie bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost,
		"http://coordinator.test/v1/workers/"+workerID+"/models",
		strings.NewReader(body))
	if withCookie {
		req.AddCookie(e.cookie)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func (e *loadEnv) envelopes(t *testing.T) []api.Envelope {
	t.Helper()
	return e.ws.envelopes(t)
}

func TestLoadModelAccepted(t *testing.T) {
	env := newLoadEnv(t)

	rec := env.post(t, "wrk_load", `{"name":"tiny"}`, true)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body = %q", rec.Code, rec.Body.String())
	}

	var resp loadModelOnWorkerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Name != "tiny" || resp.State != api.ModelStateLoading {
		t.Errorf("response = %+v, want tiny/loading", resp)
	}

	waitFor(t, time.Second, "load_model command", func() bool {
		return len(env.envelopes(t)) == 1
	})
	msg := env.envelopes(t)[0]
	if msg.Type != api.MessageLoadModel || msg.LoadModel == nil {
		t.Fatalf("message = %+v, want load_model", msg)
	}
	if msg.LoadModel.Name != "tiny" {
		t.Errorf("name = %q, want tiny", msg.LoadModel.Name)
	}
	if msg.LoadModel.URL != "http://coordinator.test/v1/models/tiny/download" {
		t.Errorf("url = %q, want the configured public URL", msg.LoadModel.URL)
	}
	if msg.LoadModel.SHA256 != env.sha {
		t.Errorf("sha256 = %q, want %q", msg.LoadModel.SHA256, env.sha)
	}
	if msg.LoadModel.Size != env.size {
		t.Errorf("size = %d, want %d", msg.LoadModel.Size, env.size)
	}

	view, err := env.reg.Get("wrk_load")
	if err != nil {
		t.Fatalf("get worker: %v", err)
	}
	if view.ModelState == nil || view.ModelState.State != api.ModelStateLoading {
		t.Errorf("stored model state = %+v, want loading", view.ModelState)
	}
}

func TestLoadModelUnknownModel(t *testing.T) {
	env := newLoadEnv(t)

	rec := env.post(t, "wrk_load", `{"name":"missing"}`, true)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404; body = %q", rec.Code, rec.Body.String())
	}
	if got := len(env.envelopes(t)); got != 0 {
		t.Errorf("sent %d commands for an unknown model, want 0", got)
	}
}

func TestLoadModelOfflineWorker(t *testing.T) {
	env := newLoadEnv(t)
	env.setNow(time.Now().Add(2 * registry.OfflineAfter))

	rec := env.post(t, "wrk_load", `{"name":"tiny"}`, true)
	if rec.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409; body = %q", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "offline") {
		t.Errorf("body = %q, want it to mention offline", rec.Body.String())
	}
	if got := len(env.envelopes(t)); got != 0 {
		t.Errorf("sent %d commands to an offline worker, want 0", got)
	}
}

func TestLoadModelNotEnoughRAM(t *testing.T) {
	env := newLoadEnv(t)
	// Just under the model's minimum plus the reserve.
	env.reg.RecordHeartbeat("wrk_load", api.Heartbeat{
		WorkerID:          "wrk_load",
		RAMTotalBytes:     8_000_000_000,
		RAMAvailableBytes: 1_000_000_000 + modelRAMReserve - 1,
	})

	rec := env.post(t, "wrk_load", `{"name":"tiny"}`, true)
	if rec.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409; body = %q", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "not enough RAM") {
		t.Errorf("body = %q, want it to mention RAM", rec.Body.String())
	}
	if got := len(env.envelopes(t)); got != 0 {
		t.Errorf("sent %d commands without enough RAM, want 0", got)
	}
}

func TestLoadModelWithoutCommandChannel(t *testing.T) {
	env := newLoadEnv(t)
	env.gw.Detach("wrk_load", env.ws)

	rec := env.post(t, "wrk_load", `{"name":"tiny"}`, true)
	if rec.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409; body = %q", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "command channel") {
		t.Errorf("body = %q, want it to mention the command channel", rec.Body.String())
	}
}

func TestLoadModelRequiresAdmin(t *testing.T) {
	env := newLoadEnv(t)

	rec := env.post(t, "wrk_load", `{"name":"tiny"}`, false)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

func TestLoadModelUnknownWorker(t *testing.T) {
	env := newLoadEnv(t)

	rec := env.post(t, "wrk_missing", `{"name":"tiny"}`, true)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404; body = %q", rec.Code, rec.Body.String())
	}
}

func TestModelFits(t *testing.T) {
	tests := []struct {
		name      string
		available uint64
		required  int64
		want      bool
	}{
		{"exactly enough", modelRAMReserve + 1_000, 1_000, true},
		{"one byte short", modelRAMReserve + 999, 1_000, false},
		{"only reserve", modelRAMReserve, 0, true},
		{"below reserve zero need", modelRAMReserve - 1, 0, true},
		{"below reserve nonzero need", modelRAMReserve - 1, 1, false},
		{"negative requirement", modelRAMReserve + 10, -5, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := modelFits(tc.available, tc.required); got != tc.want {
				t.Errorf("modelFits(%d, %d) = %v, want %v", tc.available, tc.required, got, tc.want)
			}
		})
	}
}
