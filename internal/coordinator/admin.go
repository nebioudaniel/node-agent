package coordinator

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	// adminSessionCookie is the cookie name used for admin sessions.
	adminSessionCookie = "tc_session"
	// adminSessionTTL is how long a successful login stays valid.
	adminSessionTTL = 12 * time.Hour
	// adminFailureDelay slows repeated failed logins a little. bcrypt is
	// already expensive; this is a cheap extra throttle, not a rate limiter.
	adminFailureDelay = 100 * time.Millisecond
)

// AdminAuth verifies the shared admin password with bcrypt and keeps in-memory
// sessions. Only the bcrypt hash is kept: the plaintext password is discarded
// after hashing. An empty configured password refuses every login.
type AdminAuth struct {
	mu       sync.Mutex
	hash     []byte
	sessions map[string]time.Time // session id -> expiry
	now      func() time.Time
}

// NewAdminAuth hashes password and creates an empty session store. If now is
// nil, time.Now is used. An empty password is never hashed, so every login is
// refused.
func NewAdminAuth(now func() time.Time, password string) *AdminAuth {
	if now == nil {
		now = time.Now
	}
	a := &AdminAuth{
		sessions: make(map[string]time.Time),
		now:      now,
	}
	if password != "" {
		if hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost); err == nil {
			a.hash = hash
		}
	}
	return a
}

// CheckPassword reports whether candidate matches the configured bcrypt hash.
// An unset hash (empty configured password) always returns false.
func (a *AdminAuth) CheckPassword(candidate string) bool {
	if a.hash == nil {
		return false
	}
	return bcrypt.CompareHashAndPassword(a.hash, []byte(candidate)) == nil
}

// StartSession verifies password and, on success, creates a session id made of
// 32 random bytes encoded as hex. The session expires after adminSessionTTL.
func (a *AdminAuth) StartSession(password string) (id string, expiresAt time.Time, ok bool) {
	if !a.CheckPassword(password) {
		return "", time.Time{}, false
	}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, false
	}
	id = hex.EncodeToString(raw)
	expiresAt = a.now().Add(adminSessionTTL)

	a.mu.Lock()
	a.sessions[id] = expiresAt
	a.mu.Unlock()
	return id, expiresAt, true
}

// ValidSession reports whether id names an unexpired session. Expired sessions
// are deleted when they are seen, so the map does not grow forever.
func (a *AdminAuth) ValidSession(id string) bool {
	if id == "" {
		return false
	}

	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()

	expiresAt, ok := a.sessions[id]
	if !ok {
		return false
	}
	if !now.Before(expiresAt) {
		delete(a.sessions, id)
		return false
	}
	return true
}
