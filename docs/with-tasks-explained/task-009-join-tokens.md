# Task 009 — Join Tokens and Registration Enforcement

## 1. Task overview

- **Task ID:** `task-009`
- **Project step:** Step 1.10
- **Problem:** Registration accepted any string as a join token. The coordinator
  had no way to issue, expire, limit, or label admission credentials.
- **Goal:** Add an in-memory join-token store, an admin-only endpoint that
  creates tokens, and enforce token consumption during registration. Tokens are
  hashed at rest, expire, have a maximum number of uses, and carry labels that
  are copied onto the registered worker.
- **Why it matters:** A join token is the first admission-control boundary in
  the platform. Without it, anyone who can reach the coordinator can create
  workers and receive a worker secret.
- **Dependency:** Step 1.9 wired `agent.Client` to the coordinator. Step 1.12
  will replace the in-memory token store with a PostgreSQL-backed store behind
  the same behavior.

## 2. Architecture and workflow

The coordinator owns token creation. An operator (or later a UI) calls the
admin endpoint with `X-Admin-Key`. Agents send the plain token once during
registration. The coordinator stores only the SHA-256 hash and copies the
token's labels onto the new worker.

```mermaid
flowchart TD
    Admin[Operator] -->|POST /v1/join-tokens + X-Admin-Key| Create[handleCreateJoinToken]
    Create -->|ttl, max_uses, labels| Store[TokenStore.Create]
    Store -->|plain token once| Admin
    Store -->|sha256 only| Memory[(in-memory map)]
    Agent[agent.Client] -->|POST /v1/workers/register + join_token| Register[handleRegister]
    Register -->|Consume(plain)| Store
    Store -->|valid: labels| Register
    Register -->|labels copied| Registry[registry.Register]
    Register -->|201 worker_id + secret| Agent
    Store -->|unknown / expired / used up| Err[ErrTokenInvalid]
    Err -->|401 invalid join token| Agent
```

The admin route is registered even when `TC_ADMIN_KEY` is empty. It then
rejects every request, because an empty configured key must never mean "no
authentication".

## 3. Files changed

| File | Responsibility | What changed |
|---|---|---|
| `internal/coordinator/tokens.go` | Join-token state, creation, consumption, admin-key comparison | New file. `TokenStore`, `token`, `ErrTokenInvalid`, `Create`, `Consume`, `copyTokenLabels`, `adminKeyMatches`. |
| `internal/coordinator/server.go` | Coordinator HTTP handlers | `Server` now holds `tokens` and `adminKey`; `NewHandler` takes both; `handleRegister` consumes a token and passes labels; new `handleCreateJoinToken` and request/response types. |
| `internal/coordinator/registry/registry.go` | In-memory worker storage | `Register` accepts `labels` and defensively copies them. |
| `internal/coordinator/server_test.go` | Handler tests | Register tests create real tokens instead of the string `"dev"`; bad-token case; label assertion; `NewHandler` call sites updated. |
| `internal/coordinator/registry/registry_test.go` | Registry tests | `Register` call sites updated for the new parameter. |
| `internal/coordinator/registry/sweep_test.go` | Sweeper tests | `Register` call sites updated for the new parameter. |
| `internal/coordinator/tokens_test.go` | Token store and endpoint tests | New fake clock, store tests, concurrency test, admin auth tests, body-limit test, label-through-register test. |
| `cmd/coordinator/main.go` | Coordinator entry point | Reads `TC_ADMIN_KEY`, creates `TokenStore`, passes both to `NewHandler`, warns when the key is empty. |
| `docs/with-tasks-explained/task-009-join-tokens.md` | Explanation | This document. |
| `docs/with-tasks-explained/README.md` | Documentation index | Added task 009. |

## 4. Functions and methods explained

### `NewTokenStore(now func() time.Time) *TokenStore`

Creates an empty store. `now` is injected so tests can move time without
sleeping. Passing `nil` falls back to `time.Now`.

### `(*TokenStore).Create(ttl time.Duration, maxUses int, labels map[string]string) (string, error)`

1. Rejects `ttl <= 0`.
2. Rejects `maxUses < 1`.
3. Reads 32 bytes from `crypto/rand` and hex-encodes them; this is the plain
   token returned to the caller exactly once.
4. Hashes the plain token with SHA-256 and uses the `[32]byte` digest as the map
   key.
5. Locks the store and records `ExpiresAt = now() + ttl`, `MaxUses`, `Used = 0`,
   and a **copy** of the labels.
6. Returns the plain token.

The plain token is never stored. Callers that lose it must create a new one.

### `(*TokenStore).Consume(plain string) (map[string]string, error)`

1. Hashes the presented token.
2. Takes the store's single mutex.
3. Looks up the hash. Missing → `ErrTokenInvalid`.
4. Checks `now() < ExpiresAt`. At or after expiry → `ErrTokenInvalid`.
5. Checks `Used < MaxUses`. Exhausted → `ErrTokenInvalid`.
6. Increments `Used` while still holding the lock.
7. Returns a **copy** of the labels.

Steps 3–6 happen under one lock, so two concurrent registrations cannot both
consume the final use.

### `adminKeyMatches(got, want string) bool`

Returns false immediately when the configured key `want` is empty. Otherwise it
hashes both strings with SHA-256 and compares the fixed-size digests with
`crypto/subtle.ConstantTimeCompare`. Hashing first keeps the comparison length
independent of the configured key length.

### `(*Server).handleCreateJoinToken`

1. Rejects a request whose `X-Admin-Key` does not match `TC_ADMIN_KEY` with
   `401`.
2. Limits the body to 1 MB.
3. Decodes `{"ttl_seconds", "max_uses", "labels"}`.
4. Calls `TokenStore.Create`.
5. Returns `201` with the plain token and its absolute expiry time.

The token and key are never logged.

### `(*Server).handleRegister` (changed)

After decoding the request body, it calls `s.tokens.Consume(req.JoinToken)`.
Any error becomes `401 invalid join token`; the handler does not reveal whether
the token was unknown, expired, or exhausted. On success it passes the returned
labels to `registry.Register`.

### `(*Registry).Register` (changed)

Takes `labels map[string]string`, copies them before locking, and stores the
copy on the new `Worker`. `View` already copied labels on read, so callers
cannot mutate live state.

## 5. Algorithms and logic

No complex algorithm is used. The core logic is a single locked
check-and-increment:

```text
lock
  token = map[sha256(plain)]
  if missing or now >= expires or used >= max -> error
  used++
  return copy(labels)
unlock
```

This is the in-memory equivalent of the later SQL rule:

```sql
UPDATE join_tokens
SET used_count = used_count + 1
WHERE token_hash = $1
  AND expires_at > now()
  AND used_count < max_uses
RETURNING labels;
```

Complexity: `Create` and `Consume` are O(1) average time; returned labels cost
O(number of labels) to copy. The store uses O(number of live tokens) space.

## 6. Engineering decisions

| Decision | Why we chose it | Alternative | Trade-off |
|---|---|---|---|
| Store SHA-256, not the plain token | A leaked store does not directly reveal usable credentials | Store plaintext | Hashes are one-way; the plain token must be delivered once |
| One mutex around check + increment | Prevents two goroutines from both taking the last use | Per-token lock / atomics | Coarse lock, but token operations are tiny and rare |
| Return one `ErrTokenInvalid` for all failures | Callers cannot probe which tokens exist or why one failed | Distinct errors | Less diagnostic detail for operators |
| Inject the clock | Expiry and reuse tests are deterministic with no sleeps | `time.Now` directly | Slightly more wiring |
| Empty `TC_ADMIN_KEY` rejects everything | An empty env var must not accidentally disable auth | Treat empty as "no auth" | Coordinator needs explicit configuration to issue tokens |
| Constant-time admin comparison | Reduces timing side channels on a long-lived admin secret | `==` | Small extra hashing cost |
| Copy labels in both directions | Prevents callers from mutating token or worker state through shared maps | Store the caller's map | Extra allocation per token/worker |

## 7. Go concepts and patterns learned

- **Injected clock:** a `func() time.Time` field, like the registry already uses,
  makes time-dependent behavior testable.
- **`crypto/rand` vs `math/rand`:** admission credentials need
  cryptographically secure randomness. `math/rand` is for jitter/backoff, not
  secrets.
- **`[32]byte` map key:** the output of `sha256.Sum256` is comparable and can be
  used directly as a map key; no hex conversion is needed internally.
- **`sync.Mutex`:** protects the map and the mutable `Used` counter. `RLock`
  would not help because `Consume` writes.
- **Copies at boundaries:** maps are reference types. Copying on input and
  output prevents aliasing bugs that the race detector may not catch.
- **`crypto/subtle`:** `ConstantTimeCompare` avoids data-dependent early exit.
- **Table-driven tests:** the admin-auth cases and validation cases are tables.
- **Goroutine stress test:** 50 goroutines compete for 10 uses under `-race`.

The design is not a formal GoF pattern; it is a small repository-style store
with dependency injection.

## 8. Testing explained

`internal/coordinator/tokens_test.go` contains:

- `TestTokenStoreCreateAndConsume` — create, valid first/second use, third use
  fails, token is 64 hex characters.
- `TestTokenStoreCreateValidation` — non-positive TTL and `max_uses < 1` fail.
- `TestTokenStoreReuseBeyondMaxUsesFails` — exactly `MaxUses` successes.
- `TestTokenStoreExpiry` — valid before expiry, invalid at exactly expiry.
- `TestTokenStoreUnknownTokenFails` — unknown token returns the same error.
- `TestTokenStoreLabelsAreCopied` — mutating input or returned labels cannot
  change stored labels.
- `TestTokenStoreConcurrentConsumeHonorsMaxUses` — 50 goroutines, `max_uses=10`,
  exactly 10 successes.
- `TestAdminKeyMatches` — empty configured key never matches; matching/wrong/
  prefix cases.
- `TestCreateJoinTokenEndpointAuth` — missing key, wrong key, empty configured
  key, and correct key.
- `TestCreateJoinTokenEndpointResponse` — 201, token usable, expiry matches the
  injected clock, response does not contain the admin key.
- `TestCreateJoinTokenEndpointBodyTooLarge` — 1 MB limit returns 413.
- `TestRegisterAppliesTokenLabelsToList` — register with a labeled single-use
  token, reuse returns 401, and `GET /v1/workers` shows the labels.

Existing register tests were updated to create a real token instead of sending
`"dev"`. The bad-token case asserts `401 invalid join token`.

Commands and actual results:

```text
$ go vet ./...
$ echo "VET_EXIT=$?"
VET_EXIT=0
```

```text
$ go test -race -count=3 ./...
ok  	node-agent/cmd/agent	1.872s
?   	node-agent/cmd/coordinator	[no test files]
ok  	node-agent/internal/agent	6.567s
ok  	node-agent/internal/api	3.377s
ok  	node-agent/internal/coordinator	6.161s
ok  	node-agent/internal/coordinator/registry	4.944s
ok  	node-agent/internal/server	2.734s
?   	node-agent/internal/specs	[no test files]
```

Manual check against a real coordinator (`TC_ADMIN_KEY=test-admin`):

```text
--- create token (admin key present) ---
{"token":"fdb4d8105d032b567b633eeb0dcbdd16bff00587f011d43701cc81fa3a93a07f","expires_at":"2026-11-30T13:11:24.868579+03:00"}
HTTP 201
--- first use (register) ---
{"worker_id":"wrk_ed3715e72ca1","secret":"422be3ecdd13dd403a2ba364a7fc3b77d8a8338deaa333d825521aef617c9bc4","heartbeat_seconds":5}
HTTP 201
--- reuse same token ---
invalid join token
HTTP 401
--- missing admin key on join-token endpoint ---
unauthorized
HTTP 401
--- create 1s token, wait 2s, use it (expired) ---
invalid join token
HTTP 401
--- GET /v1/workers (labels) ---
{"id":"wrk_ed3715e72ca1","hostname":"manual-host","labels":{"pool":"gpu","zone":"a"},"status":"pending"}
--- coordinator log (must not contain token or admin key) ---
time=2026-11-30T12:11:24.805+03:00 level=INFO msg="coordinator listening" addr=127.0.0.1:19090
```

## 9. Execution walkthrough

1. Operator starts the coordinator with `TC_ADMIN_KEY=test-admin`.
2. Operator posts a token request with TTL 3600s, `max_uses=1`, and labels
   `{"pool":"gpu","zone":"a"}`.
3. The coordinator checks the admin header, creates 32 random bytes, stores
   `sha256(plain)`, and returns the plain token once.
4. Agent posts `{"join_token":"fdb4...","specs":{...}}`.
5. `Consume` finds the hash, sees the token unexpired and unused, increments
   `Used` to 1, and returns copies of the labels.
6. The coordinator creates a worker ID and secret, stores the secret hash and
   the token labels, and returns `201`.
7. A second registration with the same token finds `Used == MaxUses` and gets
   `401 invalid join token`.
8. A token created with TTL 1s is rejected after 2 seconds.
9. A token request without `X-Admin-Key` gets `401`.
10. `GET /v1/workers` shows the worker with its labels and no secret.

## 10. Important lessons

- Admission control belongs on the server, not in the agent.
- Empty credentials must fail closed. "Unset" is not "disabled".
- Store hashes, return plaintext once, and copy maps at every boundary.
- Concurrency correctness for use limits requires one atomic
  check-and-increment.
- A single generic error prevents token probing.
- Never log credentials, even at debug level.

## 11. Questions to test my understanding

1. Why is the map key a `[32]byte` SHA-256 digest instead of the 64-character
   hex string?
2. Why does `Consume` take the write lock even though it mostly reads?
3. What happens if `TC_ADMIN_KEY` is unset and a request sends
   `X-Admin-Key: `? Why is that the safe behavior?
4. Why is `time.Duration` validation necessary in `Create`, and what could go
   wrong without it?
5. How would you change `TokenStore` to use PostgreSQL without changing
   `handleRegister`'s behavior?

## 12. Future considerations

- **Necessary now:** keep the in-memory store until Step 1.12; document that
  tokens are lost on coordinator restart.
- **Potential later:** move token storage behind an interface implemented by
  PostgreSQL; add audit logging of token creation (never the token itself);
  expire stale map entries to bound memory.
- **Unnecessary complexity now:** rate limiting the admin endpoint, per-token
  scopes, token revocation lists, and a UI. The single admin key and TTL/use
  limits are enough for Phase 1.
