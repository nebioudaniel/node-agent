package coordinator

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"node-agent/internal/coordinator/registry"

	"golang.org/x/crypto/bcrypt"
)

// fastAdminAuth behaves like NewAdminAuth but stores a minimum-cost bcrypt
// hash. Verification logic is identical; only the deliberately slow production
// cost is skipped so the test suite stays quick. TestAdminAuthSessionIDShape
// still exercises NewAdminAuth at the real cost.
func fastAdminAuth(now func() time.Time, password string) *AdminAuth {
	if now == nil {
		now = time.Now
	}
	admin := &AdminAuth{
		sessions: make(map[string]time.Time),
		now:      now,
	}
	if password != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
		if err != nil {
			panic(err)
		}
		admin.hash = hash
	}
	return admin
}

// testAdmin returns an AdminAuth configured with a known password and a valid
// session cookie for it. Tests that only need an authenticated request use it.
func testAdmin(t *testing.T) (*AdminAuth, *http.Cookie) {
	t.Helper()
	const password = "test-admin-password"
	admin := fastAdminAuth(nil, password)
	id, _, ok := admin.StartSession(password)
	if !ok {
		t.Fatal("StartSession with the configured password failed")
	}
	return admin, &http.Cookie{Name: adminSessionCookie, Value: id}
}

func TestAdminAuthCheckPassword(t *testing.T) {
	tests := []struct {
		name       string
		configured string
		candidate  string
		want       bool
	}{
		{"matching", "correct horse", "correct horse", true},
		{"wrong", "correct horse", "battery staple", false},
		{"empty candidate", "correct horse", "", false},
		{"empty configured password refuses empty", "", "", false},
		{"empty configured password refuses anything", "", "anything", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			admin := fastAdminAuth(nil, tc.configured)
			if got := admin.CheckPassword(tc.candidate); got != tc.want {
				t.Fatalf("CheckPassword(%q) = %v, want %v", tc.candidate, got, tc.want)
			}
		})
	}
}

func TestAdminAuthSessionIDShape(t *testing.T) {
	admin := NewAdminAuth(nil, "pw")
	id, expiresAt, ok := admin.StartSession("pw")
	if !ok {
		t.Fatal("StartSession failed")
	}
	if len(id) != 64 {
		t.Errorf("len(session id) = %d, want 64 hex chars (32 bytes)", len(id))
	}
	for _, r := range id {
		if !strings.ContainsRune("0123456789abcdef", r) {
			t.Fatalf("session id contains non-hex rune %q: %s", r, id)
		}
	}
	if got := time.Until(expiresAt); got > adminSessionTTL || got < adminSessionTTL-time.Minute {
		t.Errorf("session TTL = %v, want about %v", got, adminSessionTTL)
	}
	if !admin.ValidSession(id) {
		t.Error("fresh session is not valid")
	}
	if admin.ValidSession("unknown") {
		t.Error("unknown session is valid")
	}
}

func TestAdminSessionExpiry(t *testing.T) {
	clock := newFakeClock()
	admin := fastAdminAuth(clock.Now, "pw")
	id, _, ok := admin.StartSession("pw")
	if !ok {
		t.Fatal("StartSession failed")
	}

	clock.Advance(adminSessionTTL - time.Second)
	if !admin.ValidSession(id) {
		t.Fatal("session expired before its TTL")
	}

	clock.Advance(2 * time.Second)
	if admin.ValidSession(id) {
		t.Fatal("session still valid after its TTL")
	}

	// Expired sessions are deleted when seen so the map cannot grow forever.
	admin.mu.Lock()
	n := len(admin.sessions)
	admin.mu.Unlock()
	if n != 0 {
		t.Errorf("expired session still in map: %d entries", n)
	}
}

func TestAdminLoginEndpoint(t *testing.T) {
	admin := fastAdminAuth(nil, "correct horse")
	h := NewHandler(registry.New(nil), NewTokenStore(nil), admin)

	// Wrong password: 401, no cookie, generic body.
	wrongReq := httptest.NewRequest(http.MethodPost, "/v1/admin/login", strings.NewReader(`{"password":"battery staple"}`))
	wrongRec := httptest.NewRecorder()
	h.ServeHTTP(wrongRec, wrongReq)
	if wrongRec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d, want 401", wrongRec.Code)
	}
	if cookies := wrongRec.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("wrong password set cookies: %v", cookies)
	}
	if !strings.Contains(wrongRec.Body.String(), "invalid credentials") {
		t.Errorf("wrong password body = %q, want generic message", wrongRec.Body.String())
	}

	// Correct password: 200, JSON body, one hardened session cookie.
	rightReq := httptest.NewRequest(http.MethodPost, "/v1/admin/login", strings.NewReader(`{"password":"correct horse"}`))
	rightRec := httptest.NewRecorder()
	h.ServeHTTP(rightRec, rightReq)
	if rightRec.Code != http.StatusOK {
		t.Fatalf("correct password status = %d, want 200 (body: %s)", rightRec.Code, rightRec.Body.String())
	}
	var body map[string]bool
	if err := json.NewDecoder(rightRec.Body).Decode(&body); err != nil {
		t.Fatalf("decode login body: %v", err)
	}
	if !body["ok"] {
		t.Errorf("login body = %#v, want ok=true", body)
	}

	cookies := rightRec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("got %d cookies, want 1", len(cookies))
	}
	c := cookies[0]
	if c.Name != adminSessionCookie {
		t.Errorf("cookie name = %q, want %q", c.Name, adminSessionCookie)
	}
	if !c.HttpOnly {
		t.Error("session cookie is not HttpOnly")
	}
	if c.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie SameSite = %v, want Lax", c.SameSite)
	}
	if c.Path != "/" {
		t.Errorf("cookie Path = %q, want /", c.Path)
	}
	if c.MaxAge != int(adminSessionTTL/time.Second) {
		t.Errorf("cookie MaxAge = %d, want %d", c.MaxAge, int(adminSessionTTL/time.Second))
	}
	if !admin.ValidSession(c.Value) {
		t.Error("cookie value is not a valid session")
	}

	// The login response must never echo the password.
	if strings.Contains(rightRec.Body.String(), "correct horse") {
		t.Error("login response leaked the password")
	}
}

func TestAdminLoginRejectsMalformedBody(t *testing.T) {
	h := NewHandler(registry.New(nil), NewTokenStore(nil), fastAdminAuth(nil, "pw"))

	req := httptest.NewRequest(http.MethodPost, "/v1/admin/login", strings.NewReader(`not json`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestAdminLoginConcurrent(t *testing.T) {
	const goroutines = 50
	admin := fastAdminAuth(nil, "concurrent-password")
	h := NewHandler(registry.New(nil), NewTokenStore(nil), admin)

	var (
		mu      sync.Mutex
		cookies []string
		wg      sync.WaitGroup
	)
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/v1/admin/login",
				strings.NewReader(`{"password":"concurrent-password"}`))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Errorf("status = %d, want 200", rec.Code)
				return
			}
			cs := rec.Result().Cookies()
			if len(cs) != 1 {
				t.Errorf("got %d cookies, want 1", len(cs))
				return
			}
			mu.Lock()
			cookies = append(cookies, cs[0].Value)
			mu.Unlock()
		}()
	}
	wg.Wait()

	if len(cookies) != goroutines {
		t.Fatalf("got %d cookies, want %d", len(cookies), goroutines)
	}
	seen := make(map[string]bool, goroutines)
	for _, c := range cookies {
		if seen[c] {
			t.Fatalf("duplicate session id %q", c)
		}
		seen[c] = true
		if !admin.ValidSession(c) {
			t.Fatalf("session %q is not valid", c)
		}
	}
}

func TestRequireAdminProtectsWorkerList(t *testing.T) {
	admin, cookie := testAdmin(t)
	h := NewHandler(registry.New(nil), NewTokenStore(nil), admin)

	// No cookie.
	req := httptest.NewRequest(http.MethodGet, "/v1/workers", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no cookie status = %d, want 401", rec.Code)
	}

	// Bogus cookie.
	req = httptest.NewRequest(http.MethodGet, "/v1/workers", nil)
	req.AddCookie(&http.Cookie{Name: adminSessionCookie, Value: "bogus"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bogus cookie status = %d, want 401", rec.Code)
	}

	// Valid cookie.
	req = httptest.NewRequest(http.MethodGet, "/v1/workers", nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid cookie status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestExpiredCookieRejectedByEndpoint(t *testing.T) {
	clock := newFakeClock()
	admin := fastAdminAuth(clock.Now, "pw")
	id, _, ok := admin.StartSession("pw")
	if !ok {
		t.Fatal("StartSession failed")
	}
	h := NewHandler(registry.New(nil), NewTokenStore(nil), admin)

	clock.Advance(adminSessionTTL + time.Second)

	req := httptest.NewRequest(http.MethodGet, "/v1/workers", nil)
	req.AddCookie(&http.Cookie{Name: adminSessionCookie, Value: id})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired cookie status = %d, want 401", rec.Code)
	}
}
