package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"node-agent/internal/coordinator/registry"
)

// testStore returns a PostgreSQL-backed store and skips unless TC_TEST_DB is
// set. The test database is truncated, so it must be a disposable database.
func testStore(t *testing.T) (*Postgres, *pgxpool.Pool, context.Context) {
	t.Helper()

	dsn := os.Getenv("TC_TEST_DB")
	if dsn == "" {
		t.Skip("TC_TEST_DB not set")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	t.Cleanup(pool.Close)

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		t.Fatalf("ping database: %v", err)
	}
	if err := Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	// tasks references workers(id), so it must be truncated together with
	// workers or Postgres refuses the truncate.
	if _, err := pool.Exec(ctx, "TRUNCATE workers, join_tokens, models, tasks RESTART IDENTITY"); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	return NewPostgres(pool), pool, ctx
}

func TestPostgresSaveLoadAndTouchLastSeen(t *testing.T) {
	pg, _, ctx := testStore(t)

	secretHash := registry.HashSecret("worker-secret")
	w := registry.Worker{
		ID:            "wrk-1",
		Hostname:      "host-a",
		OS:            "darwin",
		Arch:          "amd64",
		CPUModel:      "Test CPU",
		CPUCores:      4,
		RAMTotalBytes: 8_000_000_000,
		Labels:        map[string]string{"pool": "gpu"},
		SecretHash:    secretHash,
	}
	if err := pg.SaveWorker(ctx, w); err != nil {
		t.Fatalf("SaveWorker: %v", err)
	}

	loaded, err := pg.LoadWorkers(ctx)
	if err != nil {
		t.Fatalf("LoadWorkers: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("LoadWorkers returned %d workers, want 1", len(loaded))
	}
	got := loaded[0]
	if got.ID != w.ID || got.Hostname != w.Hostname || got.OS != w.OS || got.Arch != w.Arch {
		t.Errorf("loaded worker = %#v, want identity fields from %#v", got, w)
	}
	if got.CPUModel != w.CPUModel || got.CPUCores != w.CPUCores || got.RAMTotalBytes != w.RAMTotalBytes {
		t.Errorf("loaded hardware = %#v, want %#v", got, w)
	}
	if !bytes.Equal(got.SecretHash[:], secretHash[:]) {
		t.Error("loaded secret hash differs")
	}
	if got.Labels["pool"] != "gpu" {
		t.Errorf("loaded labels = %#v, want pool=gpu", got.Labels)
	}
	if !got.LastSeen.IsZero() {
		t.Errorf("loaded LastSeen = %v, want zero", got.LastSeen)
	}

	// Save the same id again: it must update, not duplicate.
	w.Hostname = "host-b"
	if err := pg.SaveWorker(ctx, w); err != nil {
		t.Fatalf("second SaveWorker: %v", err)
	}
	loaded, err = pg.LoadWorkers(ctx)
	if err != nil {
		t.Fatalf("LoadWorkers after update: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("after update LoadWorkers returned %d workers, want 1", len(loaded))
	}
	if loaded[0].Hostname != "host-b" {
		t.Errorf("hostname = %q, want host-b", loaded[0].Hostname)
	}

	// Touch two workers in one call.
	w2 := w
	w2.ID = "wrk-2"
	if err := pg.SaveWorker(ctx, w2); err != nil {
		t.Fatalf("SaveWorker wrk-2: %v", err)
	}
	t1 := time.Date(2026, 11, 30, 12, 0, 0, 123000000, time.UTC)
	t2 := t1.Add(30 * time.Second)
	if err := pg.TouchLastSeen(ctx, map[string]time.Time{"wrk-1": t1, "wrk-2": t2}); err != nil {
		t.Fatalf("TouchLastSeen: %v", err)
	}
	loaded, err = pg.LoadWorkers(ctx)
	if err != nil {
		t.Fatalf("LoadWorkers after touch: %v", err)
	}
	byID := map[string]registry.Worker{}
	for _, worker := range loaded {
		byID[worker.ID] = worker
	}
	if !byID["wrk-1"].LastSeen.Equal(t1) {
		t.Errorf("wrk-1 LastSeen = %v, want %v", byID["wrk-1"].LastSeen, t1)
	}
	if !byID["wrk-2"].LastSeen.Equal(t2) {
		t.Errorf("wrk-2 LastSeen = %v, want %v", byID["wrk-2"].LastSeen, t2)
	}

	// Empty batch is a no-op.
	if err := pg.TouchLastSeen(ctx, nil); err != nil {
		t.Fatalf("empty TouchLastSeen: %v", err)
	}
}

func TestPostgresTokenConsumeRules(t *testing.T) {
	pg, _, ctx := testStore(t)

	hash := sha256.Sum256([]byte("plain-join-token"))
	expires := time.Now().Add(time.Hour)
	labels := map[string]string{"pool": "gpu", "zone": "a"}
	if err := pg.CreateToken(ctx, hash[:], expires, 2, labels); err != nil {
		t.Fatalf("CreateToken: %v", err)
	}

	for i := 0; i < 2; i++ {
		got, err := pg.ConsumeToken(ctx, hash[:])
		if err != nil {
			t.Fatalf("ConsumeToken #%d: %v", i+1, err)
		}
		if got["pool"] != "gpu" || got["zone"] != "a" {
			t.Fatalf("labels = %#v, want pool=gpu zone=a", got)
		}
	}
	if _, err := pg.ConsumeToken(ctx, hash[:]); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("ConsumeToken beyond max uses = %v, want ErrTokenInvalid", err)
	}

	expiredHash := sha256.Sum256([]byte("expired-token"))
	if err := pg.CreateToken(ctx, expiredHash[:], time.Now().Add(-time.Minute), 1, nil); err != nil {
		t.Fatalf("CreateToken expired: %v", err)
	}
	if _, err := pg.ConsumeToken(ctx, expiredHash[:]); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("ConsumeToken expired = %v, want ErrTokenInvalid", err)
	}

	unknown := sha256.Sum256([]byte("never-created"))
	if _, err := pg.ConsumeToken(ctx, unknown[:]); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("ConsumeToken unknown = %v, want ErrTokenInvalid", err)
	}
}

func TestPostgresConcurrentConsumeHonorsMaxUses(t *testing.T) {
	pg, pool, ctx := testStore(t)

	hash := sha256.Sum256([]byte("one-use-token"))
	if err := pg.CreateToken(ctx, hash[:], time.Now().Add(time.Hour), 1, nil); err != nil {
		t.Fatalf("CreateToken: %v", err)
	}

	const goroutines = 20
	var successes atomic.Int64
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			if _, err := pg.ConsumeToken(ctx, hash[:]); err == nil {
				successes.Add(1)
			} else if !errors.Is(err, ErrTokenInvalid) {
				t.Errorf("ConsumeToken error = %v, want ErrTokenInvalid or nil", err)
			}
		}()
	}
	wg.Wait()

	if got := successes.Load(); got != 1 {
		t.Fatalf("successful consumes = %d, want exactly 1", got)
	}
	var used int
	if err := pool.QueryRow(ctx, "SELECT used_count FROM join_tokens WHERE token_hash = $1", hash[:]).Scan(&used); err != nil {
		t.Fatalf("query used_count: %v", err)
	}
	if used != 1 {
		t.Fatalf("used_count = %d, want 1", used)
	}
}

func TestPostgresStoresNoPlainSecrets(t *testing.T) {
	pg, pool, ctx := testStore(t)

	workerSecret := "plain-worker-secret"
	workerHash := registry.HashSecret(workerSecret)
	if err := pg.SaveWorker(ctx, registry.Worker{
		ID:            "wrk-secret",
		Hostname:      "host",
		OS:            "test",
		Arch:          "test",
		RAMTotalBytes: 1,
		SecretHash:    workerHash,
	}); err != nil {
		t.Fatalf("SaveWorker: %v", err)
	}

	var storedWorker []byte
	if err := pool.QueryRow(ctx, "SELECT secret_hash FROM workers WHERE id = $1", "wrk-secret").Scan(&storedWorker); err != nil {
		t.Fatalf("query secret_hash: %v", err)
	}
	if string(storedWorker) == workerSecret {
		t.Fatal("workers.secret_hash contains the plain worker secret")
	}
	if !bytes.Equal(storedWorker, workerHash[:]) {
		t.Fatal("workers.secret_hash does not match the SHA-256 of the secret")
	}

	plainToken := "plain-join-token"
	tokenHash := sha256.Sum256([]byte(plainToken))
	if err := pg.CreateToken(ctx, tokenHash[:], time.Now().Add(time.Hour), 1, nil); err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	var storedToken []byte
	if err := pool.QueryRow(ctx, "SELECT token_hash FROM join_tokens WHERE token_hash = $1", tokenHash[:]).Scan(&storedToken); err != nil {
		t.Fatalf("query token_hash: %v", err)
	}
	if string(storedToken) == plainToken {
		t.Fatal("join_tokens.token_hash contains the plain join token")
	}
	if !bytes.Equal(storedToken, tokenHash[:]) {
		t.Fatal("join_tokens.token_hash does not match the SHA-256 of the token")
	}
}

func TestPostgresModels(t *testing.T) {
	pg, _, ctx := testStore(t)

	if _, err := pg.GetModel(ctx, "missing"); !errors.Is(err, ErrModelNotFound) {
		t.Fatalf("GetModel(missing) error = %v, want ErrModelNotFound", err)
	}

	m := Model{
		Name:        "tiny",
		File:        "tiny.gguf",
		SHA256:      "deadbeef",
		SizeBytes:   1000,
		MinRAMBytes: 1 << 30,
		Context:     4096,
	}
	if err := pg.AddModel(ctx, m); err != nil {
		t.Fatalf("AddModel: %v", err)
	}

	got, err := pg.GetModel(ctx, "tiny")
	if err != nil {
		t.Fatalf("GetModel: %v", err)
	}
	if got != m {
		t.Fatalf("GetModel = %+v, want %+v", got, m)
	}

	// Upsert by name.
	m.SizeBytes = 2000
	if err := pg.AddModel(ctx, m); err != nil {
		t.Fatalf("AddModel upsert: %v", err)
	}
	got, err = pg.GetModel(ctx, "tiny")
	if err != nil {
		t.Fatalf("GetModel after upsert: %v", err)
	}
	if got.SizeBytes != 2000 {
		t.Errorf("after upsert size = %d, want 2000", got.SizeBytes)
	}

	list, err := pg.ListModels(ctx)
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(list) != 1 || list[0].Name != "tiny" {
		t.Fatalf("ListModels = %+v, want one tiny model", list)
	}
}
