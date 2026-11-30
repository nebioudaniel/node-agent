package coordinator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"node-agent/internal/coordinator/registry"
	"node-agent/internal/coordinator/store"
)

// fakeClock is a race-safe clock for token tests. Tests advance it explicitly
// instead of sleeping.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestTokenStoreCreateAndConsume(t *testing.T) {
	clock := newFakeClock()
	store := NewTokenStore(clock.Now)

	plain, err := store.Create(time.Hour, 2, map[string]string{"pool": "gpu"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if len(plain) != 64 {
		t.Fatalf("len(plain) = %d, want 64 hex chars", len(plain))
	}
	if _, err := hex.DecodeString(plain); err != nil {
		t.Fatalf("plain token is not hex: %v", err)
	}

	labels, err := store.Consume(plain)
	if err != nil {
		t.Fatalf("Consume(first): %v", err)
	}
	if labels["pool"] != "gpu" {
		t.Errorf("labels[pool] = %q, want %q", labels["pool"], "gpu")
	}

	if _, err := store.Consume(plain); err != nil {
		t.Fatalf("Consume(second): %v", err)
	}
	if _, err := store.Consume(plain); err != ErrTokenInvalid {
		t.Fatalf("Consume(third) error = %v, want ErrTokenInvalid", err)
	}
}

func TestTokenStoreCreateValidation(t *testing.T) {
	store := NewTokenStore(newFakeClock().Now)

	tests := []struct {
		name    string
		ttl     time.Duration
		maxUses int
	}{
		{"zero ttl", 0, 1},
		{"negative ttl", -time.Second, 1},
		{"zero max uses", time.Hour, 0},
		{"negative max uses", time.Hour, -1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := store.Create(tc.ttl, tc.maxUses, nil); err == nil {
				t.Fatal("Create error = nil, want validation error")
			}
		})
	}
}

func TestTokenStoreReuseBeyondMaxUsesFails(t *testing.T) {
	store := NewTokenStore(newFakeClock().Now)
	plain, err := store.Create(time.Hour, 2, nil)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	for i := 0; i < 2; i++ {
		if _, err := store.Consume(plain); err != nil {
			t.Fatalf("Consume #%d: %v", i+1, err)
		}
	}
	if _, err := store.Consume(plain); err != ErrTokenInvalid {
		t.Fatalf("Consume beyond max uses error = %v, want ErrTokenInvalid", err)
	}
}

func TestTokenStoreExpiry(t *testing.T) {
	clock := newFakeClock()
	store := NewTokenStore(clock.Now)
	plain, err := store.Create(time.Minute, 5, map[string]string{"zone": "a"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	clock.Advance(59 * time.Second)
	if _, err := store.Consume(plain); err != nil {
		t.Fatalf("Consume before expiry: %v", err)
	}

	// Expiry is exclusive: at exactly ExpiresAt the token is no longer valid.
	clock.Advance(time.Second)
	if _, err := store.Consume(plain); err != ErrTokenInvalid {
		t.Fatalf("Consume at expiry error = %v, want ErrTokenInvalid", err)
	}
}

func TestTokenStoreUnknownTokenFails(t *testing.T) {
	store := NewTokenStore(newFakeClock().Now)
	if _, err := store.Consume("does-not-exist"); err != ErrTokenInvalid {
		t.Fatalf("Consume(unknown) error = %v, want ErrTokenInvalid", err)
	}
}

func TestTokenStoreLabelsAreCopied(t *testing.T) {
	store := NewTokenStore(newFakeClock().Now)
	input := map[string]string{"pool": "gpu", "zone": "a"}

	plain, err := store.Create(time.Hour, 2, input)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Mutating the caller's map after Create must not change stored labels.
	input["pool"] = "cpu"
	delete(input, "zone")

	got, err := store.Consume(plain)
	if err != nil {
		t.Fatalf("Consume: %v", err)
	}
	if got["pool"] != "gpu" || got["zone"] != "a" {
		t.Fatalf("stored labels changed by caller mutation: %#v", got)
	}

	// Mutating the returned map must not change the next Consume result.
	got["pool"] = "changed"
	again, err := store.Consume(plain)
	if err != nil {
		t.Fatalf("Consume(second): %v", err)
	}
	if again["pool"] != "gpu" {
		t.Fatalf("stored labels changed by returned-map mutation: %#v", again)
	}
}

func TestTokenStoreConcurrentConsumeHonorsMaxUses(t *testing.T) {
	store := NewTokenStore(newFakeClock().Now)
	plain, err := store.Create(time.Hour, 10, map[string]string{"pool": "gpu"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	const goroutines = 50
	var successes atomic.Int64
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			if _, err := store.Consume(plain); err == nil {
				successes.Add(1)
			}
		}()
	}
	wg.Wait()

	if got := successes.Load(); got != 10 {
		t.Fatalf("successful consumes = %d, want exactly 10", got)
	}
}

func TestAdminKeyMatches(t *testing.T) {
	tests := []struct {
		name string
		got  string
		want string
		ok   bool
	}{
		{"empty configured key never matches", "", "", false},
		{"empty configured key rejects provided key", "anything", "", false},
		{"matching", "secret", "secret", true},
		{"wrong", "wrong", "secret", false},
		{"empty provided", "", "secret", false},
		{"prefix", "sec", "secret", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := adminKeyMatches(tc.got, tc.want); got != tc.ok {
				t.Fatalf("adminKeyMatches(%q, %q) = %v, want %v", tc.got, tc.want, got, tc.ok)
			}
		})
	}
}

func TestCreateJoinTokenEndpointAuth(t *testing.T) {
	const adminKey = "admin-secret"
	body := `{"ttl_seconds":3600,"max_uses":1,"labels":{"pool":"gpu"}}`

	tests := []struct {
		name       string
		configured string
		header     string
		wantStatus int
	}{
		{"missing key", adminKey, "", http.StatusUnauthorized},
		{"wrong key", adminKey, "wrong-key", http.StatusUnauthorized},
		{"empty configured key rejects empty header", "", "", http.StatusUnauthorized},
		{"empty configured key rejects any header", "", adminKey, http.StatusUnauthorized},
		{"correct key", adminKey, adminKey, http.StatusCreated},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reg := registry.New(nil)
			store := NewTokenStore(newFakeClock().Now)
			h := NewHandler(reg, store, tc.configured)

			req := httptest.NewRequest(http.MethodPost, "/v1/join-tokens", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			if tc.header != "" {
				req.Header.Set("X-Admin-Key", tc.header)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestCreateJoinTokenEndpointResponse(t *testing.T) {
	clock := newFakeClock()
	store := NewTokenStore(clock.Now)
	h := NewHandler(registry.New(nil), store, "admin-secret")

	body := `{"ttl_seconds":3600,"max_uses":3,"labels":{"pool":"gpu"}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/join-tokens", strings.NewReader(body))
	req.Header.Set("X-Admin-Key", "admin-secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp createJoinTokenResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Token) != 64 {
		t.Errorf("len(token) = %d, want 64", len(resp.Token))
	}
	wantExpiry := clock.Now().Add(time.Hour)
	if !resp.ExpiresAt.Equal(wantExpiry) {
		t.Errorf("expires_at = %v, want %v", resp.ExpiresAt, wantExpiry)
	}
	if strings.Contains(rec.Body.String(), "admin-secret") {
		t.Error("response leaked the admin key")
	}

	// The returned token is directly usable and carries the labels.
	labels, err := store.Consume(resp.Token)
	if err != nil {
		t.Fatalf("Consume(returned token): %v", err)
	}
	if labels["pool"] != "gpu" {
		t.Errorf("labels[pool] = %q, want %q", labels["pool"], "gpu")
	}
}

func TestCreateJoinTokenEndpointBodyTooLarge(t *testing.T) {
	store := NewTokenStore(newFakeClock().Now)
	h := NewHandler(registry.New(nil), store, "admin-secret")

	large := `{"ttl_seconds":3600,"max_uses":1,"labels":{"x":"` + strings.Repeat("a", 1<<20) + `"}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/join-tokens", strings.NewReader(large))
	req.Header.Set("X-Admin-Key", "admin-secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rec.Code)
	}
}

func TestRegisterAppliesTokenLabelsToList(t *testing.T) {
	clock := newFakeClock()
	reg := registry.New(clock.Now)
	store := NewTokenStore(clock.Now)
	plain, err := store.Create(time.Hour, 1, map[string]string{"pool": "gpu", "zone": "a"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	h := NewHandler(reg, store, "admin-secret")

	specsJSON := `{"hostname":"test-machine","os":"darwin","arch":"amd64","cpu":"Test CPU","cores":4,"total_ram":8000000000}`
	regReq := httptest.NewRequest(http.MethodPost, "/v1/workers/register",
		strings.NewReader(`{"join_token":"`+plain+`","specs":`+specsJSON+`}`))
	regReq.Header.Set("Content-Type", "application/json")
	regRec := httptest.NewRecorder()
	h.ServeHTTP(regRec, regReq)
	if regRec.Code != http.StatusCreated {
		t.Fatalf("register status = %d, want 201 (body: %s)", regRec.Code, regRec.Body.String())
	}

	// Reusing the single-use token must fail with the same generic error.
	reuseReq := httptest.NewRequest(http.MethodPost, "/v1/workers/register",
		strings.NewReader(`{"join_token":"`+plain+`","specs":`+specsJSON+`}`))
	reuseRec := httptest.NewRecorder()
	h.ServeHTTP(reuseRec, reuseReq)
	if reuseRec.Code != http.StatusUnauthorized {
		t.Fatalf("reuse status = %d, want 401", reuseRec.Code)
	}

	listReq := httptest.NewRequest(http.MethodGet, "/v1/workers", nil)
	listRec := httptest.NewRecorder()
	h.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", listRec.Code)
	}

	var workers []*registry.View
	if err := json.NewDecoder(listRec.Body).Decode(&workers); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(workers) != 1 {
		t.Fatalf("list has %d workers, want 1", len(workers))
	}
	if workers[0].Labels["pool"] != "gpu" || workers[0].Labels["zone"] != "a" {
		t.Fatalf("labels = %#v, want pool=gpu zone=a", workers[0].Labels)
	}
}

type fakeTokenPersister struct {
	mu sync.Mutex

	createdHash []byte
	expires     time.Time
	maxUses     int
	labels      map[string]string

	consumeLabels map[string]string
	consumeErr    error
}

func (f *fakeTokenPersister) CreateToken(ctx context.Context, hash []byte, expires time.Time, maxUses int, labels map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createdHash = append([]byte(nil), hash...)
	f.expires = expires
	f.maxUses = maxUses
	f.labels = copyTokenLabels(labels)
	return nil
}

func (f *fakeTokenPersister) ConsumeToken(ctx context.Context, hash []byte) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.consumeErr != nil {
		return nil, f.consumeErr
	}
	return copyTokenLabels(f.consumeLabels), nil
}

func TestTokenStoreDelegatesToPersister(t *testing.T) {
	clock := newFakeClock()
	fp := &fakeTokenPersister{consumeLabels: map[string]string{"pool": "gpu"}}
	storeWithDB := NewTokenStoreWithPersister(clock.Now, fp)

	plain, err := storeWithDB.CreateContext(context.Background(), time.Hour, 4, map[string]string{"zone": "a"})
	if err != nil {
		t.Fatalf("CreateContext: %v", err)
	}
	wantHash := sha256.Sum256([]byte(plain))
	if string(fp.createdHash) != string(wantHash[:]) {
		t.Fatal("persister did not receive the SHA-256 hash of the plain token")
	}
	if !fp.expires.Equal(clock.Now().Add(time.Hour)) {
		t.Errorf("persister expiry = %v, want %v", fp.expires, clock.Now().Add(time.Hour))
	}
	if fp.maxUses != 4 {
		t.Errorf("persister maxUses = %d, want 4", fp.maxUses)
	}
	if fp.labels["zone"] != "a" {
		t.Errorf("persister labels = %#v, want zone=a", fp.labels)
	}

	labels, err := storeWithDB.ConsumeContext(context.Background(), plain)
	if err != nil {
		t.Fatalf("ConsumeContext: %v", err)
	}
	if labels["pool"] != "gpu" {
		t.Errorf("labels = %#v, want pool=gpu", labels)
	}
	labels["pool"] = "changed"
	if fp.consumeLabels["pool"] != "gpu" {
		t.Error("ConsumeContext returned a map that aliases persister state")
	}
}

func TestTokenStoreMapsPersisterErrors(t *testing.T) {
	fp := &fakeTokenPersister{consumeErr: store.ErrTokenInvalid}
	ts := NewTokenStoreWithPersister(newFakeClock().Now, fp)
	if _, err := ts.ConsumeContext(context.Background(), "tok"); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("ConsumeContext error = %v, want ErrTokenInvalid", err)
	}

	dbErr := errors.New("connection reset")
	fp.consumeErr = dbErr
	if _, err := ts.ConsumeContext(context.Background(), "tok"); !errors.Is(err, dbErr) {
		t.Fatalf("ConsumeContext error = %v, want database error", err)
	}
}
