package coordinator

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"node-agent/internal/coordinator/registry"
	"node-agent/internal/coordinator/store"
)

// newTestAuth creates a handler with one admin user and returns the user
// store, session store, and a valid session cookie for the admin.
func newTestAuth(t *testing.T) (*MemoryUserStore, *MemorySessionStore, *http.Cookie) {
	t.Helper()
	users := NewMemoryUserStore()
	sessions := NewMemorySessionStore()

	hash, err := HashPassword("admin-password")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	adminUser, err := users.CreateUser(context.Background(), "admin@example.com", hash, RoleAdmin)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}

	sessID, err := sessions.CreateSession(context.Background(), adminUser.ID, time.Now().Add(adminSessionTTL))
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	cookie := &http.Cookie{Name: adminSessionCookie, Value: sessID}
	return users, sessions, cookie
}

// newTestHandler creates a handler with one admin user and returns it along
// with the session cookie.
func newTestHandler(t *testing.T, models *ModelService, opts ...Option) (http.Handler, *http.Cookie) {
	t.Helper()
	users, sessions, cookie := newTestAuth(t)
	reg := registry.New(nil)
	h := NewHandlerWithGateway(reg, NewTokenStore(nil), users, sessions, models,
		NewGateway(nil), opts...)
	return h, cookie
}

// TestUserStoreMemory covers the in-memory UserStore implementation.
func TestUserStoreMemory(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryUserStore()

	hash, err := HashPassword("pw")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	admin, err := st.CreateUser(ctx, "admin@example.com", hash, RoleAdmin)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	if admin.Role != RoleAdmin || admin.Email != "admin@example.com" {
		t.Errorf("admin = %+v, want role admin", admin)
	}

	if _, err := st.CreateUser(ctx, "admin@example.com", hash, RoleUser); !errors.Is(err, ErrUserExists) {
		t.Errorf("duplicate create = %v, want ErrUserExists", err)
	}
	if _, err := st.CreateUser(ctx, "x@example.com", hash, "god"); !errors.Is(err, ErrInvalidRole) {
		t.Errorf("invalid role = %v, want ErrInvalidRole", err)
	}

	u, err := st.GetUserByEmail(ctx, "admin@example.com")
	if err != nil || u.ID != admin.ID {
		t.Errorf("get by email = %+v, %v", u, err)
	}
	u, err = st.GetUser(ctx, admin.ID)
	if err != nil || u.Email != "admin@example.com" {
		t.Errorf("get by id = %+v, %v", u, err)
	}
	if _, err := st.GetUser(ctx, 999); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("missing get = %v, want ErrUserNotFound", err)
	}
	if _, err := st.GetUserByEmail(ctx, "nope@example.com"); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("missing get by email = %v, want ErrUserNotFound", err)
	}

	users, err := st.ListUsers(ctx)
	if err != nil || len(users) != 1 {
		t.Errorf("list = %d, want 1", len(users))
	}
	n, err := st.CountUsers(ctx)
	if err != nil || n != 1 {
		t.Errorf("count = %d, want 1", n)
	}

	if err := st.SetUserDisabled(ctx, admin.ID, true); err != nil {
		t.Fatalf("disable: %v", err)
	}
	u, err = st.GetUser(ctx, admin.ID)
	if err != nil || !u.Disabled {
		t.Errorf("disabled = %v, want true", u.Disabled)
	}

	if err := st.SetUserRole(ctx, admin.ID, RoleUser); err != nil {
		t.Fatalf("set role: %v", err)
	}
	u, err = st.GetUser(ctx, admin.ID)
	if err != nil || u.Role != RoleUser {
		t.Errorf("role = %q, want %q", u.Role, RoleUser)
	}
}

// TestSessionStoreMemory covers the in-memory SessionStore implementation.
func TestSessionStoreMemory(t *testing.T) {
	ctx := context.Background()
	st := NewMemorySessionStore()

	id, err := st.CreateSession(ctx, 42, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	sess, err := st.GetSession(ctx, id)
	if err != nil || sess.UserID != 42 {
		t.Errorf("get session = %+v, %v", sess, err)
	}

	oldID, err := st.CreateSession(ctx, 7, time.Now().Add(-time.Second))
	if err != nil {
		t.Fatalf("create expired session: %v", err)
	}
	if _, err := st.GetSession(ctx, oldID); !errors.Is(err, ErrSessionNotFound) {
		t.Errorf("expired get = %v, want ErrSessionNotFound", err)
	}
	if _, err := st.GetSession(ctx, "does-not-exist"); !errors.Is(err, ErrSessionNotFound) {
		t.Errorf("missing get = %v, want ErrSessionNotFound", err)
	}

	if err := st.DeleteSession(ctx, id); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := st.GetSession(ctx, id); !errors.Is(err, ErrSessionNotFound) {
		t.Errorf("deleted get = %v, want ErrSessionNotFound", err)
	}

	_, _ = st.CreateSession(ctx, 9, time.Now().Add(time.Hour))
	_, _ = st.CreateSession(ctx, 9, time.Now().Add(time.Hour))
	if err := st.DeleteSessionsForUser(ctx, 9); err != nil {
		t.Fatalf("delete for user: %v", err)
	}
}

// TestRateLimiter covers the fixed-window rate limiter.
func TestRateLimiter(t *testing.T) {
	rl := NewRateLimiter(3, time.Minute)
	now := time.Now()
	rl.SetNow(func() time.Time { return now })

	for i := 0; i < 3; i++ {
		ok, _ := rl.Allow("key")
		if !ok {
			t.Errorf("attempt %d should be allowed", i+1)
		}
	}

	ok, retry := rl.Allow("key")
	if ok {
		t.Error("4th attempt should be rate limited")
	}
	if retry <= 0 {
		t.Error("retry-after should be positive")
	}

	ok, _ = rl.Allow("other-key")
	if !ok {
		t.Error("other key should be allowed")
	}

	now = now.Add(time.Minute + 1)
	rl.SetNow(func() time.Time { return now })
	ok, _ = rl.Allow("key")
	if !ok {
		t.Error("after window reset, key should be allowed again")
	}
}

// TestAuthRoleMatrix verifies route access for admin, user, and anonymous.
func TestAuthRoleMatrix(t *testing.T) {
	users := NewMemoryUserStore()
	sessions := NewMemorySessionStore()

	adminHash, _ := HashPassword("admin-pw")
	admin, _ := users.CreateUser(context.Background(), "admin@example.com", adminHash, RoleAdmin)
	userHash, _ := HashPassword("user-pw")
	regularUser, _ := users.CreateUser(context.Background(), "user@example.com", userHash, RoleUser)

	adminSess, _ := sessions.CreateSession(context.Background(), admin.ID, time.Now().Add(adminSessionTTL))
	userSess, _ := sessions.CreateSession(context.Background(), regularUser.ID, time.Now().Add(adminSessionTTL))

	adminCookie := &http.Cookie{Name: adminSessionCookie, Value: adminSess}
	userCookie := &http.Cookie{Name: adminSessionCookie, Value: userSess}

	reg := registry.New(nil)
	models := NewModelService(store.NewMemoryModelStore(), t.TempDir())
	h := NewHandlerWithGateway(reg, NewTokenStore(nil), users, sessions, models, NewGateway(nil))

	type route struct {
		method string
		path   string
		body   string
	}
	routes := []route{
		{"GET", "/v1/workers", ""},
		{"POST", "/v1/join-tokens", `{}`},
		{"POST", "/v1/models", `{}`},
		{"POST", "/v1/chat/completions", `{"model":"tiny","messages":[{"role":"user","content":"hi"}]}`},
		{"POST", "/v1/users", `{"email":"a@b.com","role":"user"}`},
		{"PATCH", "/v1/users/1/disable", `{"disabled":true}`},
	}

	for _, rt := range routes {
		t.Run(rt.method+" "+rt.path, func(t *testing.T) {
			req := httptest.NewRequest(rt.method, rt.path, strings.NewReader(rt.body))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("anonymous %s %s = %d, want 401", rt.method, rt.path, rec.Code)
			}

			req = httptest.NewRequest(rt.method, rt.path, strings.NewReader(rt.body))
			req.AddCookie(userCookie)
			rec = httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rt.path == "/v1/chat/completions" {
				if rec.Code == http.StatusUnauthorized {
					t.Errorf("user %s %s = 401, chat should allow users", rt.method, rt.path)
				}
			} else {
				if rec.Code != http.StatusUnauthorized {
					t.Errorf("user %s %s = %d, want 401", rt.method, rt.path, rec.Code)
				}
			}

			req = httptest.NewRequest(rt.method, rt.path, strings.NewReader(rt.body))
			req.AddCookie(adminCookie)
			rec = httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code == http.StatusUnauthorized {
				t.Errorf("admin %s %s = 401, should be allowed", rt.method, rt.path)
			}
		})
	}
}

// TestLoginHandler covers login success, failure, and disabled users.
func TestLoginHandler(t *testing.T) {
	users := NewMemoryUserStore()
	sessions := NewMemorySessionStore()
	hash, _ := HashPassword("correct-password")
	users.CreateUser(context.Background(), "user@example.com", hash, RoleUser)

	reg := registry.New(nil)
	models := NewModelService(store.NewMemoryModelStore(), t.TempDir())
	h := NewHandlerWithGateway(reg, NewTokenStore(nil), users, sessions, models, NewGateway(nil))

	t.Run("success", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/login",
			strings.NewReader(`{"email":"user@example.com","password":"correct-password"}`))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("login = %d, want 200", rec.Code)
		}
		cookies := rec.Result().Cookies()
		if len(cookies) != 1 || cookies[0].Name != adminSessionCookie {
			t.Errorf("cookie = %v, want session cookie", cookies)
		}
		if !cookies[0].HttpOnly {
			t.Error("cookie must be HttpOnly")
		}
	})

	t.Run("wrong password", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/login",
			strings.NewReader(`{"email":"user@example.com","password":"wrong"}`))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("bad password = %d, want 401", rec.Code)
		}
		body := rec.Body.String()
		if strings.Contains(body, "user") || strings.Contains(body, "password") {
			t.Error("error must not reveal which field is wrong")
		}
	})

	t.Run("unknown email", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/login",
			strings.NewReader(`{"email":"nope@example.com","password":"x"}`))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("unknown email = %d, want 401", rec.Code)
		}
	})

	t.Run("disabled user", func(t *testing.T) {
		users.SetUserDisabled(context.Background(), 1, true)
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/login",
			strings.NewReader(`{"email":"user@example.com","password":"correct-password"}`))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("disabled = %d, want 401", rec.Code)
		}
	})
}

// TestLogoutHandler revokes the session.
func TestLogoutHandler(t *testing.T) {
	users := NewMemoryUserStore()
	sessions := NewMemorySessionStore()
	hash, _ := HashPassword("pw")
	user, _ := users.CreateUser(context.Background(), "u@example.com", hash, RoleUser)
	sessID, _ := sessions.CreateSession(context.Background(), user.ID, time.Now().Add(adminSessionTTL))

	reg := registry.New(nil)
	models := NewModelService(store.NewMemoryModelStore(), t.TempDir())
	h := NewHandlerWithGateway(reg, NewTokenStore(nil), users, sessions, models, NewGateway(nil))

	req := httptest.NewRequest(http.MethodPost, "/v1/auth/logout", nil)
	req.AddCookie(&http.Cookie{Name: adminSessionCookie, Value: sessID})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("logout = %d, want 200", rec.Code)
	}

	if _, err := sessions.GetSession(context.Background(), sessID); !errors.Is(err, ErrSessionNotFound) {
		t.Error("session should be revoked after logout")
	}
}

// TestCreateUserHandler covers admin creating users.
func TestCreateUserHandler(t *testing.T) {
	models := NewModelService(store.NewMemoryModelStore(), t.TempDir())
	h, cookie := newTestHandler(t, models)

	t.Run("admin creates user", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1/users",
			strings.NewReader(`{"email":"new@example.com","role":"user"}`))
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Errorf("create = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("duplicate email", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1/users",
			strings.NewReader(`{"email":"new@example.com","role":"user"}`))
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Errorf("duplicate = %d, want 409", rec.Code)
		}
	})

	t.Run("anonymous rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1/users",
			strings.NewReader(`{"email":"x@example.com","role":"user"}`))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("anon = %d, want 401", rec.Code)
		}
	})
}

// TestDisableUserHandler covers enabling/disabling users.
func TestDisableUserHandler(t *testing.T) {
	users := NewMemoryUserStore()
	sessions := NewMemorySessionStore()

	// Create admin user and session.
	adminHash, _ := HashPassword("admin-pw")
	admin, _ := users.CreateUser(context.Background(), "admin@example.com", adminHash, RoleAdmin)
	adminSess, _ := sessions.CreateSession(context.Background(), admin.ID, time.Now().Add(adminSessionTTL))
	cookie := &http.Cookie{Name: adminSessionCookie, Value: adminSess}

	hash, _ := HashPassword("pw")
	target, _ := users.CreateUser(context.Background(), "target@example.com", hash, RoleUser)

	reg := registry.New(nil)
	models := NewModelService(store.NewMemoryModelStore(), t.TempDir())
	h := NewHandlerWithGateway(reg, NewTokenStore(nil), users, sessions, models, NewGateway(nil))

	t.Run("disable", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPatch, "/v1/users/"+itoa(target.ID)+"/disable",
			strings.NewReader(`{"disabled":true}`))
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("disable = %d, want 200", rec.Code)
		}
		u, _ := users.GetUser(context.Background(), target.ID)
		if !u.Disabled {
			t.Error("user should be disabled")
		}
	})

	t.Run("cannot disable self", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPatch, "/v1/users/"+itoa(admin.ID)+"/disable",
			strings.NewReader(`{"disabled":true}`))
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("disable self = %d, want 400", rec.Code)
		}
	})
}
