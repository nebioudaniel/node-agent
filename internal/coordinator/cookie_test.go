package coordinator

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"node-agent/internal/coordinator/registry"
)

func TestAdminCookieSecureOnlyOverHTTPS(t *testing.T) {
	tests := []struct {
		name       string
		proto      string
		wantSecure bool
	}{
		{"plain http", "", false},
		{"forwarded http", "http", false},
		{"forwarded https", "https", true},
		{"forwarded https with appended proto", "https, http", true},
		{"forwarded HTTPS uppercase", " HTTPS ", true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHandler(registry.New(nil), NewTokenStore(nil), NewAdminAuth(nil, "secret"))
			req := httptest.NewRequest(http.MethodPost, "/v1/admin/login", strings.NewReader(`{"password":"secret"}`))
			if tc.proto != "" {
				req.Header.Set("X-Forwarded-Proto", tc.proto)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
			}
			cookies := rec.Result().Cookies()
			if len(cookies) != 1 {
				t.Fatalf("cookies = %v, want exactly one session cookie", cookies)
			}
			if got := cookies[0].Secure; got != tc.wantSecure {
				t.Errorf("Secure = %v, want %v (X-Forwarded-Proto=%q)", got, tc.wantSecure, tc.proto)
			}
			if !cookies[0].HttpOnly {
				t.Error("session cookie must stay HttpOnly")
			}
		})
	}
}
