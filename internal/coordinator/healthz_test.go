package coordinator

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"node-agent/internal/coordinator/registry"
)

// TestHealthzIsOpenAndExposesNoData proves the health route works without an
// admin cookie and returns a fixed body, so a container health check cannot
// leak registry or model state.
func TestHealthzIsOpenAndExposesNoData(t *testing.T) {
	reg := registry.New(nil)
	srv := httptest.NewServer(NewHandler(reg, NewTokenStore(nil), NewMemoryUserStore(), NewMemorySessionStore()))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatalf("get /healthz: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if got := strings.TrimSpace(string(body)); got != `{"status":"ok"}` {
		t.Errorf("body = %q, want a fixed status object", got)
	}
	if len(resp.Cookies()) != 0 {
		t.Errorf("health response set cookies: %v", resp.Cookies())
	}
}
