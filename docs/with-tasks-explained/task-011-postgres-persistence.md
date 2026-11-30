# Task 011 — PostgreSQL Persistence

## 1. Task overview

- **Task ID:** `task-011`
- **Project step:** Step 1.12
- **Problem:** Every coordinator restart erased workers and join tokens. The whole
  system lived in maps inside one process.
- **Goal:** Persist workers and join tokens in PostgreSQL, load workers at
  startup, batch `LastSeen` writes instead of writing on every heartbeat, and
  make token consumption atomic at the database boundary.
- **Why it matters:** Durable identity is what lets a restarted coordinator keep
  the same worker IDs. Persistence also moves the one-use token guarantee from a
  mutex in one process to a database rule that survives restarts and multiple
  coordinator processes.
- **Dependency:** Step 1.10 created the in-memory token store; Step 1.11 proved
  the HTTP heartbeat contract end to end. This task keeps both behaviors and
  changes only their storage.

## 2. Architecture and workflow

```mermaid
flowchart TD
    HTTP[HTTP handler] --> Reg[Registry]
    HTTP --> Tokens[TokenStore]
    Reg -->|Persister interface| Store[Postgres store]
    Tokens -->|TokenPersister interface| Store
    Store --> PG[(PostgreSQL 16)]
    Main[coordinator main] -->|Migrate + LoadWorkers| Store
    Main -->|Add loaded workers| Reg
    HB[Heartbeat] --> Reg
    Reg -->|marks dirty only| Dirty[(dirty map)]
    Flusher[RunFlusher every 15s + shutdown] -->|one batched UPDATE| Store
```

The registry and token store depend on small interfaces (`registry.Persister`
and `coordinator.TokenPersister`). Only `internal/coordinator/store` imports
`pgx` and contains SQL. `store.Store` is the full persistence contract; the
concrete `*store.Postgres` is passed to both interfaces.

## 3. Files changed

| File | Responsibility | What changed |
|---|---|---|
| `migrations/001_init.sql` | Initial schema | Rewritten with valid PostgreSQL and Goose annotations. Creates `workers` and `join_tokens`. |
| `migrations/migrations.go` | Embedded migration files | New package exposing `migrations.FS`. |
| `internal/coordinator/store/store.go` | Persistence contract | New file. `Store` interface and `ErrTokenInvalid`. |
| `internal/coordinator/store/postgres.go` | PostgreSQL implementation | New file. `Postgres`, `NewPostgres`, `Migrate`, `SaveWorker`, `LoadWorkers`, `TouchLastSeen`, `CreateToken`, `ConsumeToken`. |
| `internal/coordinator/store/postgres_test.go` | Real database tests | New file, skipped unless `TC_TEST_DB` is set. |
| `internal/coordinator/registry/registry.go` | In-memory registry | Added `Persister`, `NewWithStore`, `Add`, dirty tracking, context-aware registration, `Register` now returns an error. |
| `internal/coordinator/registry/flush.go` | Write-behind | New file. `Flush` and `RunFlusher`. |
| `internal/coordinator/registry/persistence_test.go` | Registry + fake store tests | New file. Proves registration saves once and heartbeats only mark dirty. |
| `internal/coordinator/tokens.go` | Join-token store | Added `TokenPersister`, `NewTokenStoreWithPersister`, `CreateContext`, `ConsumeContext`; in-memory behavior unchanged when no persister is supplied. |
| `internal/coordinator/tokens_test.go` | Token tests | Added persister delegation and error-mapping tests. |
| `internal/coordinator/server.go` | HTTP handlers | Uses `ConsumeContext`/`RegisterContext`; token-store and storage failures return 500, invalid tokens still return 401. |
| `cmd/coordinator/main.go` | Startup/shutdown | Reads `DATABASE_URL`, opens a pgx pool, migrates, loads workers, starts the 15s flusher, final-flushes on shutdown, closes the pool. Falls back to in-memory when `DATABASE_URL` is empty. |
| `go.mod`, `go.sum` | Dependencies | Added `pgx/v5` and `goose/v3`. |
| `docs/with-tasks-explained/task-011-postgres-persistence.md` | Explanation | This document. |
| `docs/with-tasks-explained/README.md` | Index | Added task 011. |

## 4. Functions and methods explained

### Migration startup

`store.Migrate(ctx, pool)` wraps the pool with `stdlib.OpenDBFromPool`, points
Goose at `migrations.FS`, sets the dialect to `postgres`, and calls
`goose.UpContext`. Goose records applied versions in `goose_db_version`. Closing
the `*sql.DB` does not close the pgx pool.

### `Postgres.SaveWorker`

Upserts one worker with `INSERT ... ON CONFLICT (id) DO UPDATE`. It stores the
worker fields, JSONB labels, the secret hash bytes, stored status, nullable
`last_seen_at`, and agent version. It is called on registration, not on
heartbeat.

### `Postgres.LoadWorkers`

Selects all workers, coalesces nullable text/number fields, scans the 32-byte
secret hash, decodes JSONB labels, and restores `LastSeen` exactly as stored.
Loaded records are passed to `Registry.Add`.

### `Postgres.TouchLastSeen`

Updates many rows in **one statement** using two unnested arrays:

```sql
UPDATE workers AS w
SET last_seen_at = v.last_seen_at
FROM (
  SELECT unnest($1::text[]) AS id,
         unnest($2::timestamptz[]) AS last_seen_at
) AS v
WHERE w.id = v.id
```

It is called only by the batch flusher.

### `Postgres.CreateToken` and `Postgres.ConsumeToken`

`CreateToken` inserts the hash, expiry, maximum uses, and labels. `ConsumeToken`
does the check and increment in one statement:

```sql
UPDATE join_tokens
SET used_count = used_count + 1
WHERE token_hash = $1
  AND expires_at > now()
  AND used_count < max_uses
RETURNING labels
```

`pgx.ErrNoRows` becomes `store.ErrTokenInvalid`.

### `Registry.Add(w Worker)`

Restores a worker at startup. It copies labels and loaded-model slices, keeps the
old `LastSeen`, and marks last-reported status as `pending`. The first sweep then
reports `pending -> offline` for an old worker, which is expected startup noise.

### `Registry.RegisterContext`

Builds a `Worker`, calls `Persister.SaveWorker` first, and only then inserts it
into the in-memory map. If persistence fails, the worker is not visible in
memory. `Register` keeps the old call shape for tests and uses a background
context.

### `Registry.RecordHeartbeat`

Stamps `LastSeen` with the coordinator clock and puts the id/timestamp into the
`dirty` map. It performs no database I/O. Heartbeats are cheap.

### `Registry.Flush`

Takes a snapshot of `dirty`, clears it, and writes one batch. On error it merges
the batch back, preserving newer timestamps, so the next attempt retries. An
empty batch does nothing.

### `Registry.RunFlusher`

Ticks every 15s and calls `Flush`. On context cancellation it performs one final
flush with a fresh 5s timeout. The coordinator keeps a separate flusher context
and cancels it after `srv.Shutdown`, so the final batch includes all accepted
heartbeats.

### `TokenStore.CreateContext` / `ConsumeContext`

With a persister, `CreateContext` sends the SHA-256 hash, expiry, max uses, and
labels to the store. `ConsumeContext` delegates to the atomic database update and
maps `store.ErrTokenInvalid` to `coordinator.ErrTokenInvalid`. Without a
persister, the 1.10 in-memory map path is unchanged.

## 5. Algorithms and logic

The two important algorithms are:

1. **Write-behind batching.** Heartbeats mutate memory and add ids to a dirty set.
   A flusher periodically snapshots that set and writes one `UPDATE`. This turns
   N heartbeat writes into one write per batch window. Complexity per heartbeat
   is O(1); each flush is O(number of dirty workers).
2. **Atomic conditional update for tokens.** The database decides whether a use
   is allowed and increments in the same statement. This is correct under
   concurrency across goroutines and even across coordinator processes.

The status algorithm is unchanged: status is recomputed on read from `LastSeen`
and the injected clock. The stored `status` column is not used to decide
liveness.

## 6. Engineering decisions

| Decision | Why we chose it | Alternative | Trade-off |
|---|---|---|---|
| Persist behind interfaces | Registry/token logic stays testable and SQL-free | Registry calls pgx directly | More small types and wiring |
| Goose migrations embedded at startup | One command starts a correct schema; no external CLI step | Manual `psql` or a separate migration job | Adds goose dependency and a version table |
| `ON CONFLICT` upsert | Registration is idempotent per id | Separate insert/update paths | Overwrites all durable fields, which is fine for registration |
| One batched `UPDATE` for `LastSeen` | Heartbeats are frequent; row-by-row writes would be wasteful | Write every heartbeat | A crash can lose up to one flush window of `LastSeen` |
| Dirty set cleared before write, restored on error | New heartbeats are not lost while a write is in flight | Hold the lock during I/O | Slightly more bookkeeping |
| Keep old `LastSeen` at startup | A restarted coordinator must not claim workers are online before a heartbeat | Stamp `LastSeen = now` on load | First list shows offline/stale until agents reconnect |
| Empty `DATABASE_URL` falls back to memory | `go test ./...` and local demos do not need a database | Always require PostgreSQL | Production must set the variable; the fallback logs a warning |
| Keep status computed on read | Stored status can be stale (manual check shows `pending` while the API says `online`) | Trust the database status column | The column is informational only |

## 7. Go concepts and patterns learned

- **Repository boundary:** `store` owns SQL; registry and tokens own behavior.
- **Structural interfaces:** `*store.Postgres` satisfies both
  `registry.Persister` and `coordinator.TokenPersister` without either package
  importing the other.
- **`//go:embed`:** migration files are compiled into the binary and exposed as
  an `fs.FS`.
- **Connection pool:** `pgxpool` reuses connections; every query takes a
  `context.Context` for cancellation.
- **Upsert:** `INSERT ... ON CONFLICT` expresses "create or replace" atomically.
- **Array parameters:** `unnest($1::text[])` lets one statement update many
  rows.
- **Context ownership:** the HTTP handler passes `r.Context()`; the final flush
  uses a fresh timeout because the request/signal context is already cancelled.
- **Fake store tests:** the registry can be tested without PostgreSQL by
  implementing two methods.

The main patterns are dependency inversion (interfaces at the storage boundary)
and write-behind caching. They are real patterns here, not decoration.

## 8. Testing explained

Store tests (`internal/coordinator/store/postgres_test.go`) skip unless
`TC_TEST_DB` is set, because they truncate tables and need a disposable database.
They cover:

- save then load a worker;
- save the same id again without duplicating;
- batch `TouchLastSeen` for two workers;
- create and consume a token twice, then reject the third use;
- expired and unknown tokens;
- 20 concurrent consumers of a one-use token: exactly one succeeds and
  `used_count = 1`;
- `secret_hash` and `token_hash` contain SHA-256 bytes, never plaintext.

Registry tests with a fake store prove registration calls `SaveWorker` once,
heartbeats do not touch the store, `Flush` sends one batch, a failed flush is
retried, and `Add` keeps an old `LastSeen` and produces the expected
`pending -> offline` sweep.

Token-store tests with a fake persister prove the hash (not the plain token) is
sent to storage, labels are copied, and storage errors are mapped correctly.

Commands and actual results (PostgreSQL 16 in a disposable container):

```text
$ go vet ./...
$ echo "VET_EXIT=$?"
VET_EXIT=0
```

```text
$ TC_TEST_DB='postgres://postgres:dev@localhost:55432/postgres' go test -race -count=3 ./...
ok  	node-agent/cmd/agent	2.126s
?   	node-agent/cmd/coordinator	[no test files]
ok  	node-agent/internal/agent	6.502s
ok  	node-agent/internal/api	3.163s
ok  	node-agent/internal/coordinator	6.162s
ok  	node-agent/internal/coordinator/registry	5.603s
ok  	node-agent/internal/coordinator/store	5.833s
ok  	node-agent/internal/server	2.318s
?   	node-agent/internal/specs	[no test files]
?   	node-agent/migrations	[no test files]
```

Store test detail:

```text
=== RUN   TestPostgresSaveLoadAndTouchLastSeen
2026/11/30 12:24:01 OK   001_init.sql (37.95ms)
2026/11/30 12:24:01 goose: successfully migrated database to version: 1
--- PASS: TestPostgresSaveLoadAndTouchLastSeen (0.21s)
=== RUN   TestPostgresTokenConsumeRules
--- PASS: TestPostgresTokenConsumeRules (0.11s)
=== RUN   TestPostgresConcurrentConsumeHonorsMaxUses
--- PASS: TestPostgresConcurrentConsumeHonorsMaxUses (0.19s)
=== RUN   TestPostgresStoresNoPlainSecrets
--- PASS: TestPostgresStoresNoPlainSecrets (0.17s)
PASS
ok  	node-agent/internal/coordinator/store	2.594s
```

### Environment note

The requested `tc-pg` container already existed on this machine, and host port
5432 is occupied by a local PostgreSQL/SSH forward. To avoid touching that
environment, this task used a disposable container named `tc-pg-112` mapped to
host port 55432. The SQL and behavior are identical.

## 9. Execution walkthrough

Real manual run with three agents:

1. Start coordinator #1 with `DATABASE_URL` and `TC_ADMIN_KEY`. Goose creates
   `workers`, `join_tokens`, and `goose_db_version`.
2. Create a token with `max_uses=3` and label `{"pool":"postgres-manual"}`.
3. Start three agents, each with its own `-data-dir` and its own listen port.
4. All three register, save their workers, and heartbeat. The list shows three
   online workers with the token label.
5. Stop coordinator #1 with `SIGTERM`. The final flush writes the latest
   `LastSeen` values.
6. Wait 46 seconds. This is deliberate: `OfflineAfter` is 45s, so restored
   workers cannot look online merely because the restart was fast.
7. Freeze the agents, start coordinator #2 against the same database, and list
   immediately.
8. The same three IDs appear, all `offline`, with the same labels. This proves
   `LoadWorkers -> Add` worked and old `LastSeen` was preserved.
9. Resume the agents. They use their saved identity files, so they heartbeat
   without registering again.
10. Six seconds later, all three are online with the same IDs.
11. `psql` shows three worker rows with 64-hex-character SHA-256 secret hashes
    and one token row with `used_count=3` and a SHA-256 token hash.

Actual manual output:

```text
=== before restart: GET /v1/workers ===
{"id":"wrk_11b2b5c9853c","hostname":"Nebas-MacBook-Pro.local","labels":{"pool":"postgres-manual"},"status":"online"}
{"id":"wrk_816e07538f08","hostname":"Nebas-MacBook-Pro.local","labels":{"pool":"postgres-manual"},"status":"online"}
{"id":"wrk_dc97f95e535c","hostname":"Nebas-MacBook-Pro.local","labels":{"pool":"postgres-manual"},"status":"online"}
ids before: wrk_11b2b5c9853c,wrk_816e07538f08,wrk_dc97f95e535c
=== immediately after restart: GET /v1/workers ===
{"id":"wrk_11b2b5c9853c","hostname":"Nebas-MacBook-Pro.local","labels":{"pool":"postgres-manual"},"status":"offline"}
{"id":"wrk_816e07538f08","hostname":"Nebas-MacBook-Pro.local","labels":{"pool":"postgres-manual"},"status":"offline"}
{"id":"wrk_dc97f95e535c","hostname":"Nebas-MacBook-Pro.local","labels":{"pool":"postgres-manual"},"status":"offline"}
ids after restore: wrk_11b2b5c9853c,wrk_816e07538f08,wrk_dc97f95e535c
IDs unchanged: yes
=== 6s after resume: GET /v1/workers ===
{"id":"wrk_11b2b5c9853c","hostname":"Nebas-MacBook-Pro.local","labels":{"pool":"postgres-manual"},"status":"online"}
{"id":"wrk_816e07538f08","hostname":"Nebas-MacBook-Pro.local","labels":{"pool":"postgres-manual"},"status":"online"}
{"id":"wrk_dc97f95e535c","hostname":"Nebas-MacBook-Pro.local","labels":{"pool":"postgres-manual"},"status":"online"}
ids online: wrk_11b2b5c9853c,wrk_816e07538f08,wrk_dc97f95e535c
no re-registration: yes
=== psql: workers (hash, never plain secret) ===
        id        |        hostname         | status  |         last_seen_at          |                         secret_hash_hex
------------------+-------------------------+---------+-------------------------------+------------------------------------------------------------------
 wrk_11b2b5c9853c | Nebas-MacBook-Pro.local | pending | 2026-11-30 09:25:14.720309+00 | c0710393c8ba21f77683ecc71b76caf6ca797f2f45ad9cee07f4c347a99ddc9f
 wrk_816e07538f08 | Nebas-MacBook-Pro.local | pending | 2026-11-30 09:25:14.692424+00 | ae43e4c70b2e0fdc5614e076a39b7d555e3c7bb833522f76ad97d9aa7cc9e06b
 wrk_dc97f95e535c | Nebas-MacBook-Pro.local | pending | 2026-11-30 09:25:14.715965+00 | bddda97e8ec2820df8da426250771a9fac8caadcae2cf5f950319d394456746b
(3 rows)
=== psql: join_tokens (hash, used_count=3) ===
 id | max_uses | used_count |           labels            |                          token_hash_hex
----+----------+------------+-----------------------------+------------------------------------------------------------------
  1 |        3 |          3 | {"pool": "postgres-manual"} | a0878a7aa5c0422d86f8468f90a19aee4140e0b01fd6aa8dfb85b718af8870a2
(1 row)
```

The `status` column is `pending` because this task updates only `last_seen_at`
in the write-behind path. The API's `status` is computed from `LastSeen` and
correctly shows online/offline. That is intentional.

## 10. Important lessons

- Persistence belongs behind an interface; business logic should not know SQL.
- Write-behind is a trade-off: fewer writes, but a crash can lose the last
  flush window.
- Atomic token use must be enforced by the database, not by a read-then-write in
  Go.
- Loading old timestamps is not the same as marking workers online. Status is
  derived.
- Graceful shutdown needs an explicit final flush after the HTTP server stops.
- A 45s offline threshold means a restart test must wait longer than 45s if it
  wants to prove "not online immediately".
- Never store or log plain secrets; hashes are the durable form.

## 11. Questions to test my understanding

1. Why does the registry keep a dirty map instead of calling `TouchLastSeen` in
   `RecordHeartbeat`?
2. Why is `ConsumeToken` a single `UPDATE ... WHERE ... RETURNING` rather than a
   `SELECT` followed by an `UPDATE`?
3. Why does the manual restart check wait 46 seconds before restarting the
   coordinator?
4. Why can `psql` show `status = pending` while `GET /v1/workers` says `online`?
5. What happens to a flush batch if `TouchLastSeen` fails, and how are newer
   heartbeats protected?
6. Why does closing the `*sql.DB` created by `stdlib.OpenDBFromPool` not close
   the pgx pool?

## 12. Future considerations

- **Necessary now:** keep the in-memory fallback for tests and local runs; keep
  the 15s flush and final flush.
- **Potential later:** make registration and token consumption one database
  transaction so a storage failure cannot consume a token without saving the
  worker; persist agent version on a slower cadence; add a `/healthz` database
  check; move local PostgreSQL into `compose.yaml` with a non-conflicting port.
- **Unnecessary complexity now:** multi-coordinator leader election, change data
  capture, per-heartbeat writes, or a separate migration service. Phase 1 needs
  one durable coordinator process.
