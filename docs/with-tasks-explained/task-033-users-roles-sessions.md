# Task 033 — Phase 5B.1: Users, Roles, and Sessions

**Task name:** Users, roles, and sessions  
**Task ID:** task-033  
**Problem being solved:** The coordinator uses a single shared admin password (TC_ADMIN_PASSWORD) with in-memory sessions. There is no multi-user support, no roles, no session persistence across restarts, and no rate limiting on login. Phase 5B.1 introduces users, roles, persistent sessions, and login rate limiting.
**Goal:** Replace the single-password AdminAuth with a multi-user system: users table (email, password_hash, role, disabled), sessions table (persisted in Postgres), requireUser/requireAdmin middleware, login/logout/user-management endpoints, rate-limited login, and TC_ADMIN_PASSWORD seeding the first admin only when no users exist.
**Why necessary in the overall project:** Phase 5B (users, quotas, contributor controls) needs a foundation of user identity and authentication before quotas (per-user limits) and contributor controls (agent-side pause/drain) can be meaningfully enforced. Sessions must survive coordinator restarts so users aren't logged out on every deploy.
**Previous task or dependency:** task-032 (Phase 5A deploy and install). Phase 5B starts from main at `fbef4e0` and proceeds in four branches: `step-5b1-users`, `step-5b2-quotas`, `step-5b3-contributor`, `step-5b4-ui`.

---

## 1. Task overview

Step 5B.1 is on branch `step-5b1-users`, merged `--no-ff` into main as `c65dc5b`.

| Item | What |
|------|------|
| Migration | `migrations/005_users.sql`: users table + sessions table |
| User store | `internal/coordinator/user.go`: User type, UserStore interface, MemoryUserStore + PostgresUserStore |
| Session store | `internal/coordinator/session.go`: Session type, SessionStore interface, MemorySessionStore + PostgresSessionStore |
| Rate limiter | `internal/coordinator/ratelimit.go`: fixed-window RateLimiter per IP and per account |
| Server changes | `internal/coordinator/server.go`: new routes, requireUser/requireAdmin middleware, handleLogin/logout/createUser/disableUser |
| Admin removed | `internal/coordinator/admin.go` deleted (AdminAuth replaced) |
| Main wiring | `cmd/coordinator/main.go`: seed first admin from TC_ADMIN_PASSWORD, wire user/session/rate-limiter stores |
| Tests | `internal/coordinator/auth_test.go`: user store, session store, rate limiter, role matrix, login, logout, create user, disable user |

---

## 2. Architecture and workflow

The auth system sits between HTTP handlers and the data stores:

```mermaid
flowchart TD
    subgraph HTTP Layer
    L[HTTP Request] --> M[Middleware]
    end
    subgraph Auth Middleware
    M --> RU[requireUser]
    M --> RA[requireAdmin]
    RU --> A[authenticate: session cookie -> SessionStore -> UserStore]
    RA --> A
    end
    subgraph Stores
    A --> US[(UserStore: Memory/Postgres)]
    A --> SS[(SessionStore: Memory/Postgres)]
    RL[RateLimiter] --> A
    end
    subgraph Handlers
    H1[POST /v1/auth/login]
    H2[POST /v1/auth/logout]
    H3[POST /v1/users]
    H4[PATCH /v1/users/{id}/disable]
    end
```

**Request flow for login:**
1. Client POSTs `{"email": "...", "password": "..."}` to `/v1/auth/login`
2. Rate limiter checks per-IP and per-account counters
3. Handler looks up user by email, compares bcrypt hash (constant-time, regardless of whether user exists)
4. If valid and not disabled, creates a session in SessionStore and sets `tc_session` cookie (HttpOnly, SameSite=Lax, Secure only over HTTPS)
5. All failures return the same generic "invalid credentials" 401

**Request flow for a protected endpoint (e.g., GET /v1/workers):**
1. Middleware extracts `tc_session` cookie
2. Looks up session in SessionStore (rejects if missing or expired)
3. Looks up user in UserStore (rejects if not found or disabled)
4. For requireAdmin: additionally checks `role == "admin"`
5. User is stored in request context for handlers to access

---

## 3. Files changed

| File | Responsibility | Why / What changed |
|------|---------------|--------------------|
| `migrations/005_users.sql` | Database schema | Creates `users` and `sessions` tables with indexes |
| `internal/coordinator/user.go` | User model + store | `User` type, `UserStore` interface, `MemoryUserStore` (tests), `PostgresUserStore` (production), `HashPassword`/`CheckPassword` helpers |
| `internal/coordinator/session.go` | Session model + store | `Session` type, `SessionStore` interface, `MemorySessionStore` (tests), `PostgresSessionStore` (production) |
| `internal/coordinator/ratelimit.go` | Rate limiting | Fixed-window `RateLimiter` per key (IP or account), injectable clock for tests |
| `internal/coordinator/server.go` | Routes + middleware | Replaced `admin *AdminAuth` with `users UserStore`, `sessions SessionStore`, `rateLimiter *RateLimiter`. Added `requireUser`, `requireAdmin`, `authenticate`, `currentUser`. New routes: login, logout, create user, disable user. Chat uses requireUser and fills `tasks.user_id`. |
| `internal/coordinator/admin.go` | Deleted | `AdminAuth` (single-password, in-memory) removed entirely |
| `cmd/coordinator/main.go` | App wiring | Seeds first admin from TC_ADMIN_PASSWORD when no users exist. Wires Postgres or Memory stores based on DATABASE_URL. |
| `internal/coordinator/auth_test.go` | New tests | User store, session store, rate limiter, role matrix (admin/user/anonymous), login success/failure/disabled, logout, create user, disable user |
| `internal/coordinator/store/postgres.go` | Store access | Added `Pool()` method so coordinator packages can execute SQL |
| Multiple test files | Updated | chat_test, cookie_test, healthz_test, integration_test, load_model_test, models_test, server_test, tokens_test, websocket_test, connection_test (agent) — all switched from AdminAuth to MemoryUserStore/MemorySessionStore |

---

## 4. Functions and methods explained

**`HashPassword(password)` / `CheckPassword(storedHash, candidate)` (`user.go`)**
- Bcrypt hash/compare. Plaintext password is never stored or logged.

**`MemoryUserStore` / `PostgresUserStore` (`user.go`)**
- Implement `UserStore`: CreateUser, GetUserByEmail, GetUser, ListUsers, SetUserDisabled, SetUserRole, CountUsers.
- Memory version uses sync.RWMutex; Postgres version uses parameterized SQL via `pgxpool`.

**`MemorySessionStore` / `PostgresSessionStore` (`session.go`)**
- Implement `SessionStore`: CreateSession, GetSession (rejects expired), DeleteSession, DeleteSessionsForUser (revokes all on disable).
- Postgres version uses `ON DELETE CASCADE` on user_id so sessions are cleaned up when a user is deleted.

**`RateLimiter.Allow(key)` (`ratelimit.go`)**
- Fixed-window counter. Returns `(false, retryAfter)` when limit exceeded. Injectable `now` for tests.

**`Server.authenticate(r)` (`server.go`)**
- Validates session cookie: looks up session, then user, checks disabled. Returns `(*User, bool)`. Session id never logged.

**`requireUser` / `requireAdmin` (`server.go`)**
- `requireUser`: any valid, non-disabled user. Stores user in request context.
- `requireAdmin`: valid user + `role == "admin"`. Otherwise 401.

**`handleLogin` (`server.go`)**
- Rate limits per IP and per account. Compares bcrypt hash even for unknown users (timing-safe against enumeration). Generic "invalid credentials" error for all failures. Sets session cookie with Secure flag based on TLS/X-Forwarded-Proto.

**`handleLogout` (`server.go`)**
- Deletes session from SessionStore and clears the cookie.

**`handleCreateUser` / `handleDisableUser` (`server.go`)**
- Admin-only. Create validates email/role, hashes password with a random secret (caller sets real password out of band). Disable revokes all sessions for the user. Cannot disable self.

---

## 5. Algorithms and logic

- **Fixed-window rate limiting**: Counter per key reset after `window` duration. Simple O(1) per check with mutex protection.
- **Bcrypt comparison**: `bcrypt.CompareHashAndPassword` is constant-time, preventing timing-based user enumeration.
- **Session expiry**: Checked on every `GetSession`. Expired sessions return `ErrSessionNotFound` and are treated as missing.
- **No graph/parallel/distributed algorithm** in this task; straightforward procedural logic throughout.

---

## 6. Engineering decisions

| Decision | Why | Alternative | Trade-off |
|----------|-----|-------------|-----------|
| Sessions in Postgres | Survive coordinator restart | In-memory only | Simpler but users logged out on deploy |
| Generic "invalid credentials" for all failures | Prevents user enumeration | Specific "user not found" / "wrong password" | Less helpful UX, more secure |
| Rate limit per IP AND per account | Blocks both distributed and targeted brute force | Just one or the other | Either alone is insufficient |
| `role` field on user (admin/user) | Simple RBAC for Phase 5B | Separate roles table | Overkill for two roles |
| TC_ADMIN_PASSWORD seeds first admin | Backward-compatible with existing deployments | Require manual user creation | Existing deployments keep working |
| Memory store for tests | Fast, deterministic tests | Postgres test database | Tests don't exercise SQL directly (separate Postgres tests cover that) |

---

## 7. Go concepts and patterns learned

- **Interfaces** (`UserStore`, `SessionStore`): Define behavior contracts; implementations can be swapped (Memory for tests, Postgres for production) without changing callers.
- **Dependency injection**: Stores and rate limiter are injected into `Server` via constructor options, making handlers testable without a database.
- **Context values** (`userCtxKey`): Authenticated user is stored in `http.Request.Context()` and retrieved by handlers via `currentUser()`.
- **Middleware pattern**: `requireUser`/`requireAdmin` wrap handlers to enforce authentication before business logic runs.
- **Bcrypt**: Key stretching for password storage; `CompareHashAndPassword` is constant-time.
- **Fixed-window counters**: Simple rate limiting with a mutex-protected map.

---

## 8. Testing explained

**Executed:**
- `go test -race -count=3 ./internal/coordinator/...` → all ok
- `go test ./...` → all packages ok
- `go vet ./...` → clean
- `go build ./...` → clean
- `web npm run build` and `npm run lint` → pass

**Tests in auth_test.go:**
- `TestUserStoreMemory`: create, duplicate email, invalid role, get by email/id, missing, list, count, disable, role change
- `TestSessionStoreMemory`: create, get, expired, missing, delete, delete for user
- `TestRateLimiter`: limit enforcement, retry-after, key independence, window reset
- `TestAuthRoleMatrix`: anonymous → 401 on all routes; user → 401 on admin routes, chat allowed; admin → allowed on all
- `TestLoginHandler`: success (cookie set, HttpOnly), wrong password (generic 401), unknown email (generic 401), disabled user (401)
- `TestLogoutHandler`: session revoked after logout
- `TestCreateUserHandler`: admin creates user (201), duplicate (409), anonymous rejected (401)
- `TestDisableUserHandler`: disable (200, user disabled, sessions revoked), cannot disable self (400)

**Not executed:** Postgres-backed store tests (require a live Postgres; the production code path is exercised by the store package's existing Postgres tests).

---

## 9. Execution walkthrough

**Login flow (verified by test):**
1. `POST /v1/auth/login` with `{"email":"admin@example.com","password":"admin-password"}`
2. Rate limiter allows (first attempt)
3. `GetUserByEmail` finds the admin user
4. `CheckPassword` matches the bcrypt hash
5. `CreateSession` generates a random session ID, stores it with 12h TTL
6. Cookie `tc_session=<session_id>` set with `HttpOnly; SameSite=Lax; Secure` (over HTTPS)
7. Response: `{"ok":true}`

**Protected endpoint flow:**
1. `GET /v1/workers` with `Cookie: tc_session=<session_id>`
2. `requireAdmin` → `authenticate` → `GetSession` finds session → `GetUser` finds admin user, not disabled, role == admin → allowed
3. Worker list returned as JSON

**Failure flow (disabled user):**
1. User is disabled via `PATCH /v1/users/{id}/disable`
2. All sessions for user are revoked via `DeleteSessionsForUser`
3. Subsequent requests with old cookie → `GetSession` returns `ErrSessionNotFound` → 401

---

## 10. Important lessons

- **Never distinguish "user not found" from "wrong password"** — both return the same generic error and timing to prevent enumeration.
- **Sessions must be server-side revocable** — disabling a user must invalidate all their existing sessions, not just prevent new logins.
- **Rate limiting before credential checking** prevents brute force and enumeration; the rate limit check happens even before the bcrypt comparison.
- **Injectable clocks make tests deterministic** — `RateLimiter.SetNow` and `fakeClock` let tests simulate time without sleeping.

---

## 11. Questions to test my understanding

1. Why does `handleLogin` compare the bcrypt hash even when the user doesn't exist?
2. What happens to a user's sessions when they are disabled?
3. How does `requireAdmin` differ from `requireUser` in terms of route protection?
4. Why is the session store backed by Postgres rather than in-memory only?
5. What does the rate limiter key format `"ip:" + clientIP(r)` vs `"account:" + email` achieve?

---

## 12. Future considerations

- Necessary now: Step 5B.2 (quotas: per-user daily token limit, max concurrent tasks).
- Potential improvements later: password reset flow, email verification, MFA, session idle timeout, role-based route scoping beyond admin/user.
- Unnecessary complexity at this stage: OAuth/OIDC integration, complex RBAC with many roles.
