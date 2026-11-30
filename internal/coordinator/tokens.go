package coordinator

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"sync"
	"time"
)

// ErrTokenInvalid is returned for every unusable join token: unknown, expired,
// or already at its use limit. Callers learn nothing about which case it was.
var ErrTokenInvalid = errors.New("invalid join token")

// token is the stored state of one join token. The plain token is never kept;
// only its SHA-256 hash is used as the map key.
type token struct {
	ExpiresAt time.Time
	MaxUses   int
	Used      int
	Labels    map[string]string
}

// TokenStore is an in-memory, concurrency-safe join-token store. now is
// injected so tests can advance time without sleeping.
type TokenStore struct {
	mu     sync.Mutex
	tokens map[[32]byte]*token
	now    func() time.Time
}

// NewTokenStore creates an empty store. If now is nil, time.Now is used.
func NewTokenStore(now func() time.Time) *TokenStore {
	if now == nil {
		now = time.Now
	}
	return &TokenStore{
		tokens: make(map[[32]byte]*token),
		now:    now,
	}
}

// Create makes a new join token and returns the plain text exactly once. The
// store keeps only the SHA-256 hash. ttl must be positive and maxUses at
// least 1. Labels are copied so later caller mutations cannot change the
// token's labels.
func (t *TokenStore) Create(ttl time.Duration, maxUses int, labels map[string]string) (string, error) {
	if ttl <= 0 {
		return "", errors.New("join token ttl must be > 0")
	}
	if maxUses < 1 {
		return "", errors.New("join token max_uses must be >= 1")
	}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	plain := hex.EncodeToString(raw)
	hash := sha256.Sum256([]byte(plain))

	t.mu.Lock()
	defer t.mu.Unlock()
	t.tokens[hash] = &token{
		ExpiresAt: t.now().Add(ttl),
		MaxUses:   maxUses,
		Labels:    copyTokenLabels(labels),
	}
	return plain, nil
}

// Consume checks that plain names a live, unused token and, if so, counts one
// use under the same lock. Every failure returns ErrTokenInvalid. The returned
// labels are a copy, so the caller cannot mutate stored state.
func (t *TokenStore) Consume(plain string) (map[string]string, error) {
	hash := sha256.Sum256([]byte(plain))

	t.mu.Lock()
	defer t.mu.Unlock()

	tok, ok := t.tokens[hash]
	if !ok {
		return nil, ErrTokenInvalid
	}
	if !t.now().Before(tok.ExpiresAt) {
		return nil, ErrTokenInvalid
	}
	if tok.Used >= tok.MaxUses {
		return nil, ErrTokenInvalid
	}

	tok.Used++
	return copyTokenLabels(tok.Labels), nil
}

// copyTokenLabels returns a copy of labels. A nil map becomes nil.
func copyTokenLabels(labels map[string]string) map[string]string {
	if labels == nil {
		return nil
	}
	out := make(map[string]string, len(labels))
	for k, v := range labels {
		out[k] = v
	}
	return out
}

// adminKeyMatches compares got with want in constant time. An empty configured
// key never matches: an unset TC_ADMIN_KEY must disable the endpoint, not
// open it. Both values are hashed first so the comparison length does not
// depend on the configured key.
func adminKeyMatches(got, want string) bool {
	if want == "" {
		return false
	}
	gotHash := sha256.Sum256([]byte(got))
	wantHash := sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(gotHash[:], wantHash[:]) == 1
}
