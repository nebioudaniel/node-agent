# Task 014 — Admin Login with Password and Sessions (Step 2.3)

## 1. Task overview

- **Task ID:** `task-014`
- **Project step:** Step 2.3
- **Problem being solved:** Admin-only endpoints (`GET /v1/workers`,
  `POST /v1/join-tokens`) were protected by a shared `X-Admin-Key` header from
  `TC_ADMIN_KEY`. That is awkward in a browser, it sends the secret on every
  request, and the dashboard cannot use it without exposing the key in client
  JavaScript.
- **Goal:** Replace the header with a real login:
  - `POST /v1/admin/login` accepts `{"password":"..."}`.
  - The password is checked against a bcrypt hash of `TC_ADMIN_PASSWORD`.
  - A successful login returns a random, HttpOnly session cookie.
  - Admin endpoints accept the cookie and reject everything else with 401.
  - An unset or empty `TC_ADMIN_PASSWORD` refuses every login.
- **Why it is necessary in the overall project:** The Step 2.4 dashboard needs a
  safe way to call admin APIs from a browser. A cookie session is the standard
  answer and keeps the secret out of JavaScript.
- **Previous task or dependency:** task-009 (join tokens and the old admin key);
  task-003 (worker list).

## 2. Architecture and workflow

```mermaid
sequenceDiagram
    participant Browser
    participant Coordinator
    participant AdminAuth

    Browser->>Coordinator: POST /v1/admin/login {"password":"..."}
    Coordinator->>AdminAuth: StartSession(password)
    AdminAuth->>AdminAuth: bcrypt.CompareHashAndPassword
    alt wrong password
        AdminAuth-->>Coordinator: ok=false
        Coordinator-->>Browser: 401 invalid credentials (after 100ms)
    else correct password
        AdminAuth->>AdminAuth: 32 random bytes -> hex, expiry = now + 12h
        AdminAuth-->>Coordinator: id, expiresAt, ok=true
        Coordinator-->>Browser: 200 {"ok":true} + Set-Cookie tc_session
    end

    Browser->>Coordinator: GET /v1/workers (Cookie: tc_session=...)
    Coordinator->>AdminAuth: ValidSession(id)
    alt valid and unexpired
        Coordinator-->>Browser: 200 [workers]
    else missing, unknown, or expired
        Coordinator-->>Browser: 401 unauthorized
    end
```

The session store is in memory. A coordinator restart logs everyone out; that is
acceptable for a single-coordinator local deployment and avoids a new database
table in this phase.

## 3. Files changed

| File | Responsibility | What changed |
|---|---|---|
| `internal/coordinator/admin.go` | Admin password + sessions | New `AdminAuth`: bcrypt hash, in-memory sessions, expiry, injectable clock. |
| `internal/coordinator/server.go` | HTTP routes | `Server.adminKey` became `Server.admin *AdminAuth`; added login handler and `requireAdmin`; protected the worker list and join-token creation. |
| `internal/coordinator/tokens.go` | Token store | Removed `adminKeyMatches` and the now-unused `crypto/subtle` import. |
| `cmd/coordinator/main.go` | Startup | Reads `TC_ADMIN_PASSWORD` instead of `TC_ADMIN_KEY` and builds `NewAdminAuth`. |
| `internal/coordinator/admin_test.go` | Tests | Login, cookie attributes, expiry, empty password, 50 concurrent logins, middleware. |
| `internal/coordinator/server_test.go` | Tests | Uses a real admin cookie for list calls. |
| `internal/coordinator/tokens_test.go` | Tests | Replaced `X-Admin-Key` cases with cookie cases. |
| `internal/coordinator/integration_test.go` | Tests | Builds `NewAdminAuth` for the full-stack test. |
| `go.mod`, `go.sum` | Dependencies | `golang.org/x/crypto` upgraded to v0.59.0 for bcrypt. |
| `docs/with-tasks-explained/task-014-admin-login.md` | This document | Created. |
| `docs/with-tasks-explained/README.md` | Index | Added task 014. |

## 4. Functions and methods explained

### `type AdminAuth struct`

```go
type AdminAuth struct {
    mu       sync.Mutex
    hash     []byte
    sessions map[string]time.Time // session id -> expiry
    now      func() time.Time
}
```

- `hash` is the bcrypt hash of the configured password. The plaintext is never
  stored.
- `sessions` maps a random session id to its expiry time.
- `now` is injectable so tests can jump forward without sleeping.
- `mu` guards `sessions`; `hash` is written once at construction and then only
  read.

### `func NewAdminAuth(now func() time.Time, password string) *AdminAuth`

- Uses `time.Now` when `now` is nil.
- Hashes a non-empty password with `bcrypt.DefaultCost` (cost 10).
- An empty password is never hashed, so `CheckPassword` always returns false.
  This makes "unset environment variable" fail closed.

### `func (a *AdminAuth) CheckPassword(candidate string) bool`

Returns false when no hash exists, otherwise compares with
`bcrypt.CompareHashAndPassword`. bcrypt handles salting and constant-time
comparison internally.

### `func (a *AdminAuth) StartSession(password string) (id string, expiresAt time.Time, ok bool)`

1. Verify the password.
2. Read 32 bytes from `crypto/rand`.
3. Encode them as 64 lowercase hex characters.
4. Store `id -> now + 12h` under the mutex.

The id is 256 bits of entropy, so guessing is not a realistic attack.

### `func (a *AdminAuth) ValidSession(id string) bool`

- Empty ids are invalid.
- Missing ids are invalid.
- If the expiry is not after `now`, the entry is deleted and the session is
  invalid. Deleting on read keeps the map from growing with dead sessions.
- Otherwise the session is valid.

### `func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc`

Middleware in the same style as `requireWorker`:

```go
cookie, err := r.Cookie(adminSessionCookie)
if err != nil || s.admin == nil || !s.admin.ValidSession(cookie.Value) {
    http.Error(w, "unauthorized", http.StatusUnauthorized)
    return
}
next(w, r)
```

`s.admin == nil` is defensive: a zero-value `Server` in a unit test cannot
panic.

### `func (s *Server) handleAdminLogin(w, r)`

- Caps the body at 1 MiB with `http.MaxBytesReader`.
- Decodes `{"password":"..."}`; malformed JSON is 400.
- On failure it sleeps `100ms` and returns the same `401 invalid credentials`
  for every case. The delay is a cheap throttle, not a real rate limiter;
  bcrypt itself is already expensive.
- On success it sets:

```go
http.SetCookie(w, &http.Cookie{
    Name:     "tc_session",
    Value:    id,
    Path:     "/",
    HttpOnly: true,
    SameSite: http.SameSiteLaxMode,
    Expires:  expiresAt,
    MaxAge:   int(adminSessionTTL / time.Second), // 43200
})
```

and writes `{"ok":true}`.

`HttpOnly` keeps the cookie away from JavaScript (XSS cannot read it).
`SameSite=Lax` blocks most cross-site POSTs while still allowing normal
navigation. `Secure` is not set because local development runs over plain HTTP;
production should add it behind HTTPS.

### `cmd/coordinator/main.go`

```go
adminPassword := os.Getenv("TC_ADMIN_PASSWORD")
if adminPassword == "" {
    slog.Warn("TC_ADMIN_PASSWORD is empty; admin login is disabled")
}
admin := coordinator.NewAdminAuth(nil, adminPassword)
srv := &http.Server{
    Addr:    *addr,
    Handler: coordinator.NewHandler(reg, tokens, admin),
}
```

## 5. Algorithms and logic

- **Password verification:** bcrypt hash comparison, O(2^cost) by design.
- **Session creation:** 32 random bytes, hex encoding, O(1).
- **Session lookup:** map lookup plus an expiry comparison, O(1) average.
- **Cleanup:** expired entries are deleted lazily when looked up. No background
  sweeper is needed because sessions are only useful when presented.

## 6. Engineering decisions

| Decision | Why we chose it | Alternative | Trade-off |
|---|---|---|---|
| bcrypt password | Slow by design, salted, standard | Plain comparison of `TC_ADMIN_KEY` | One dependency and ~100ms per login |
| HttpOnly cookie session | Browser-friendly; secret never in JS | `X-Admin-Key` header | Needs CSRF awareness for state-changing routes |
| In-memory session map | No schema change; simple | Sessions table in Postgres | Logout on restart; single coordinator only |
| 12-hour TTL | Long enough for a work day | Short TTL with refresh | No sliding expiry |
| Empty password refuses all | Fail closed on misconfiguration | Treat empty as "no auth" | Operator must set the variable |
| Generic 401 + 100ms delay | Do not reveal whether a password exists | Detailed errors | Slight latency on failures |
| SameSite=Lax, not Strict | Normal navigation keeps the cookie | Strict | Lax still permits top-level GET navigation |
| No `Secure` flag locally | `http://localhost` has no TLS | Always Secure | Must add `Secure` in production |
| Test hashes at `bcrypt.MinCost` | Production cost makes `-race -count=3` very slow on this machine | Use default cost everywhere | Tests skip the cost factor, not the algorithm |

## 7. Go concepts and patterns learned

- **`crypto/rand` vs `math/rand`:** session ids must be unpredictable, so they
  come from the OS CSPRNG.
- **`http.SetCookie` / `r.Cookie`:** the standard library handles cookie
  serialization and parsing.
- **Middleware as a function wrapper:** `requireAdmin(next)` returns a
  `http.HandlerFunc`, composing authentication without touching handlers.
- **Closures over `s`:** the middleware captures the `*Server`, so it can reach
  the session store.
- **Injectable clock:** `now func() time.Time` makes expiry tests deterministic.
- **Mutex scope:** lock only around the map, never around bcrypt, so logins do
  not serialize on the session lock.
- **Fail-closed configuration:** the absence of a secret disables access rather
  than opening it.
- **Test-only cost reduction:** `bcrypt.MinCost` keeps the same verification
  code path while removing the deliberate production slowdown.

## 8. Testing explained

New tests in `internal/coordinator/admin_test.go`:

- `TestAdminAuthCheckPassword` — matching, wrong, empty candidate, and empty
  configured password.
- `TestAdminAuthSessionIDShape` — 64 hex characters, ~12h expiry, fresh session
  valid, unknown session invalid. This test uses the real
  `NewAdminAuth`/`DefaultCost` path.
- `TestAdminSessionExpiry` — fake clock; valid just before the TTL, invalid
  after it, and the expired entry is removed from the map.
- `TestAdminLoginEndpoint` — wrong password gives 401 with no cookie and a
  generic body; correct password gives 200, `ok:true`, and one cookie with
  `HttpOnly`, `SameSite=Lax`, `Path=/`, `MaxAge=43200`. It also checks that the
  password is not echoed.
- `TestAdminLoginRejectsMalformedBody` — invalid JSON gives 400.
- `TestAdminLoginConcurrent` — 50 goroutines log in at once; every request
  succeeds and every session id is unique and valid.
- `TestRequireAdminProtectsWorkerList` — no cookie 401, bogus cookie 401, valid
  cookie 200.
- `TestExpiredCookieRejectedByEndpoint` — an expired cookie gets 401 from the
  real route.

Updated tests:

- `server_test.go` now creates an admin and a cookie, and adds the cookie to
  every `GET /v1/workers` call.
- `tokens_test.go` replaces the old header matrix with missing/unknown/valid
  cookie cases and an "empty configured password refuses login" case.
- `integration_test.go` passes `NewAdminAuth(nil, "integration-admin-key")`.

Commands executed and results:

```text
$ gofmt -l ./cmd ./internal
(no output)

$ go vet ./...
VET_EXIT=0

$ go test -race -count=1 ./...
ok  	node-agent/cmd/agent	2.040s
?   	node-agent/cmd/coordinator	[no test files]
ok  	node-agent/internal/agent	4.077s
ok  	node-agent/internal/api	3.582s
ok  	node-agent/internal/coordinator	23.558s
ok  	node-agent/internal/coordinator/registry	3.022s
ok  	node-agent/internal/coordinator/store	2.471s
ok  	node-agent/internal/metrics	2.793s
ok  	node-agent/internal/server	1.892s
?   	node-agent/internal/specs	[no test files]
?   	node-agent/migrations	[no test files]
TEST_EXIT=0
```

The first run of the suite took 60 seconds because every test used bcrypt cost
10 under the race detector. After switching test-only hashes to `bcrypt.MinCost`
the coordinator package dropped to ~8.5s while one test still exercises the real
cost. The pre-merge `-count=3` run is recorded in the merge report.

## 9. Execution walkthrough

Real run: coordinator on `:9090` with
`TC_ADMIN_PASSWORD='correct horse battery staple'`, in-memory storage.

```text
$ /tmp/coordinator -addr :9090
time=2026-12-02T18:04:41.986+03:00 level=WARN msg="DATABASE_URL is not set; using in-memory storage"
time=2026-12-02T18:04:42.066+03:00 level=INFO msg="coordinator listening" addr=:9090
```

Wrong password twice:

```text
$ curl -s -o /tmp/login1.body -w "STATUS=%{http_code}\n" -X POST http://localhost:9090/v1/admin/login -d '{"password":"wrong"}'
STATUS=401
$ cat /tmp/login1.body
invalid credentials

$ curl -s -o /tmp/login2.body -w "STATUS=%{http_code}\n" -X POST http://localhost:9090/v1/admin/login -d '{"password":"also-wrong"}'
STATUS=401
$ cat /tmp/login2.body
invalid credentials
```

An earlier attempt printed `STATUS=000` for these two curls because the shell
backgrounded the whole `go build && ... && coordinator` chain, so the requests
raced the build. That was a command-sequencing mistake, not an application
failure; the re-run above is the real result.

Correct password:

```text
$ curl -s -D /tmp/login3.headers -c /tmp/tc-cookies.txt -o /tmp/login3.body -w "STATUS=%{http_code}\n" -X POST http://localhost:9090/v1/admin/login -d '{"password":"correct horse battery staple"}'
STATUS=200
$ grep -i '^set-cookie' /tmp/login3.headers
Set-Cookie: tc_session=e8e1c06c537e4ebcec6741ed5da8f719ed797a8ed303c1619dbd14d1f360715e; Path=/; Expires=Thu, 03 Dec 2026 03:04:42 GMT; Max-Age=43200; HttpOnly; SameSite=Lax
$ cat /tmp/login3.body
{"ok":true}
```

Cookie jar and protected list:

```text
$ curl -s -b /tmp/tc-cookies.txt -o /tmp/list.body -w "STATUS=%{http_code}\n" http://localhost:9090/v1/workers
STATUS=200
$ cat /tmp/list.body
[]

$ curl -s -o /tmp/list-anon.body -w "STATUS=%{http_code}\n" http://localhost:9090/v1/workers
STATUS=401
$ cat /tmp/list-anon.body
unauthorized
```

Creating a join token with the cookie, then enrolling an agent, proved that
worker authentication is independent of admin auth:

```text
$ curl -s -b /tmp/tc-cookies.txt -X POST http://localhost:9090/v1/join-tokens -H 'Content-Type: application/json' -d '{"ttl_seconds":3600,"max_uses":1,"labels":{"lab":"room-204"}}' -w "STATUS=%{http_code}\n"
STATUS=201
{"token":"aa9efb5d4dc230beace2a5acd851ad87c89bbb79cb2aadc509650d997d7c3480","expires_at":"2026-12-02T19:04:55.886044+03:00"}

$ curl -s -b /tmp/tc-cookies.txt http://localhost:9090/v1/workers | jq -c '.[] | {id, hostname, status, labels, last_seen, "last.cpu_percent": .last.cpu_percent, "last.ram_available_bytes": .last.ram_available_bytes}'
{"id":"wrk_9a384f9385d8","hostname":"Nebas-MacBook-Pro.local","status":"online","labels":{"lab":"room-204"},"last_seen":"2026-12-02T18:05:37.779235+03:00","last.cpu_percent":38.089627051194384,"last.ram_available_bytes":2128863232}
```

The agent's first heartbeat logged `unknown worker` because it had a saved
identity from the earlier Step 2.2 coordinator. The client correctly deleted
that identity, re-registered with the new token, and then heartbeated normally.
That behavior is existing Step 1.8 logic, not a change in this step.

## 10. Important lessons

- Never treat an empty secret as "authentication disabled but open". Fail
  closed.
- A browser-facing admin API wants a cookie, not a custom header.
- `HttpOnly` protects against XSS reading the session; `SameSite` reduces CSRF
  exposure. Neither replaces HTTPS in production.
- Session ids must come from a CSPRNG, not a counter or `math/rand`.
- Lock only the shared map. bcrypt work should happen outside the mutex.
- Test the expiry boundary with an injected clock instead of sleeping.
- Expensive-by-design algorithms need a test strategy; lowering cost in tests is
  fine as long as one test still uses the production setting.

## 11. Questions to test my understanding

1. Why does an empty `TC_ADMIN_PASSWORD` refuse every login instead of allowing
   anonymous access?
2. What exactly is stored in memory after startup, and where did the plaintext
   password go?
3. Why is `crypto/rand` required for session ids?
4. What do `HttpOnly` and `SameSite=Lax` each protect against, and what do they
   not protect against?
5. Why is the session mutex not held during `bcrypt.CompareHashAndPassword`?
6. Why do expired sessions get deleted on lookup instead of by a background
   sweeper?
7. What breaks if the coordinator restarts while a dashboard is logged in?

## 12. Future considerations

- **Necessary for production:** set the cookie's `Secure` flag behind HTTPS, and
  add CSRF protection or require a custom header on state-changing admin routes.
- **Potential later:** persist sessions so restarts do not log everyone out;
  add rate limiting and audit logging for failed logins; support multiple admin
  users instead of one shared password.
- **Unnecessary complexity now:** OAuth, user tables, refresh tokens, or a
  separate auth service for a single-operator local platform.
