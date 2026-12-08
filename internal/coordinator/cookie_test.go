package coordinator

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"node-agent/internal/coordinator/registry"
)

// TestAuthCookieSecureOnlyOverHTTPS verifies the session cookie Secure flag is
// set only over TLS or X-Forwarded-Proto=https.
func TestAuthCookieSecureOnlyOverHTTPS(t *testing.T) {
	users := NewMemoryUserStore()
	sessions := NewMemorySessionStore()

	hash, err := HashPassword("secret")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	adminUser, err := users.CreateUser(context.Background(), "admin@example.com", hash, RoleAdmin)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	_, err = sessions.CreateSession(context.Background(), adminUser.ID, time.Now().Add(adminSessionTTL))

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
		t.Run("login "+tc.name, func(t *testing.T) {
			h := NewHandler(registry.New(nil), NewTokenStore(nil), users, sessions)
			req := httptest.NewRequest(http.MethodPost, "/v1/auth/login",
				strings.NewReader(`{"email":"admin@example.com","password":"secret"}`))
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
