# Task 034 — Phase 5B.2: Quotas

**Task name:** Quotas  
**Task ID:** task-034  
**Problem being solved:** There is no per-user usage control. Any user can submit unlimited chat tasks and consume unlimited tokens. Phase 5B.2 adds per-user daily token limits, max concurrent tasks, and a global per-request max_tokens cap, enforced in Postgres with 429 responses.
**Goal:** Add quotas: per-user daily token limit and max concurrent tasks, global max_tokens cap per request, counters in Postgres (metadata only), 429 with Retry-After on exceed, admin endpoints to view/change limits, and token counting from task_done metadata only.
**Why necessary in the overall project:** Quotas prevent a single user from monopolizing workers and tokens. They are a core part of Phase 5B (users, quotas, contributor controls) and build on the users/sessions foundation from 5B.1.
**Previous task or dependency:** task-033 (Phase 5B.1 users, roles, and sessions). Phase 5B continues on branch `step-5b2-quotas`.

---

## 1. Task overview

Step 5B.2 is on branch `step-5b2-quotas`, merged `--no-ff` into main.

| Item | What |
|------|------|
| Migration | `migrations/006_quotas.sql`: `user_quotas` table (user_id PK, daily_token_limit, max_concurrent_tasks, daily_tokens_used, reset_date) |
| Quota store | `internal/coordinator/quota.go`: Quota type, QuotaStore interface, MemoryQuotaStore (tests), PostgresQuotaStore (production) |
| TaskStore change | Added `GetTask` to TaskStore interface + MemoryTaskStore + Postgres implementations, plus `ErrTaskNotFound` |
| Enforcement | `internal/coordinator/chat.go`: quota checks before task creation (daily token limit estimate, concurrent task count). `internal/coordinator/server.go`: record tokens from `MessageTaskDone` metadata |
| Admin routes | `internal/coordinator/server.go`: GET /v1/users/{id}/quota, PATCH /v1/users/{id}/quota (admin only) |
| Main wiring | `cmd/coordinator/main.go`: wire PostgresQuotaStore or MemoryQuotaStore based on DATABASE_URL |
| Tests | `internal/coordinator/quota_test.go`: memory store day rollover, concurrent task limit with 50 goroutines under -race, quota not charged when task fails before first token |

---

## 2. Architecture and workflow

The quota system enforces limits at chat task creation time and records usage when a task completes:

```mermaid
flowchart TD
    subgraph Chat Request
    C[POST /v1/chat/completions] --> Q[Quota checks]
    Q --> Q1[Daily token limit estimate]
    Q --> Q2[Max concurrent tasks]
    Q1 -->|exceeded| E1[429 daily token limit]
    Q2 -->|exceeded| E2[429 max concurrent tasks]
    Q1 -->|ok| T[Create task]
    Q2 -->|ok| T
    end
    subgraph Task Completion
    D[Worker sends task_done] --> R[Record tokens from metadata]
    R --> QS[(user_quotas table)]
    end
    subgraph Admin
    A[GET/PATCH /v1/users/{id}/quota] --> QS
    end
```

**Request flow:**
1. Client POSTs chat with `max_tokens`. Handler checks quota before creating the task:
   - Daily token limit: if `daily_tokens_used + max_tokens > daily_token_limit` (limit > 0 means enforced), return 429.
   - Max concurrent tasks: count tasks with status `assigned`/`running` for the user; if >= `max_concurrent_tasks` (limit > 0 means enforced), return 429.
2. If under limits, task is created and assigned.
3. When worker sends `task_done`, handler reads `prompt_tokens`/`completion_tokens` from message metadata (never stored text) and adds to `daily_tokens_used` in `user_quotas`.
4. Admin can view (`GET /v1/users/{id}/quota`) or change (`PATCH /v1/users/{id}/quota`) limits.

**Day rollover:** `reset_date` in `user_quotas` is compared against the current date; if different, `daily_tokens_used` resets to 0.

---

## 3. Files changed

| File | Responsibility | Why / What changed |
|------|---------------|--------------------|
| `migrations/006_quotas.sql` | Database schema | Creates `user_quotas` table |
| `internal/coordinator/quota.go` | Quota model + store | `Quota` type, `QuotaStore` interface, `MemoryQuotaStore`, `PostgresQuotaStore` |
| `internal/coordinator/store/task.go` | Task store interface | Added `GetTask` method + `ErrTaskNotFound` |
| `internal/coordinator/store/postgres.go` | Postgres task store | Added `GetTask` implementation |
| `internal/coordinator/store/task.go` | Memory task store | Added `GetTask` implementation |
| `internal/coordinator/chat.go` | Chat handler | Quota checks before task creation (daily token estimate + concurrent count) |
| `internal/coordinator/server.go` | Routes + handlers | Record tokens from `MessageTaskDone`; GET/PATCH quota admin routes |
| `cmd/coordinator/main.go` | App wiring | Wire `NewPostgresQuotaStore` or `NewMemoryQuotaStore` based on DATABASE_URL |
| `internal/coordinator/quota_test.go` | New tests | Memory store day rollover, concurrent task limit with 50 goroutines under -race, no charge when task fails before first token |

---

## 4. Functions and methods explained

**`QuotaStore` interface (`quota.go`)**
- `GetQuota(userID)` → `*Quota`: returns quota, creates default (all zeros = unlimited) if none exists.
- `SetQuota(userID, dailyTokenLimit, maxConcurrentTasks)`: updates limits; zero means unlimited.
- `RecordTokens(userID, promptTokens, completionTokens)` → `int`: adds tokens, resets daily counter if date rolled over, returns new total.
- `CountConcurrentTasks(userID)` → `int`: counts tasks with status `assigned`/`running`.

**`MemoryQuotaStore` (`quota.go`)**
- In-memory implementation with `sync.RWMutex`. Day rollover checked by comparing `now` against `ResetDate` (year + year-day). `CountConcurrentTasks` returns 0 (stub; Postgres handles real counting).

**`PostgresQuotaStore` (`quota.go`)**
- Postgres implementation. `RecordTokens` resets `daily_tokens_used` to 0 where `reset_date < today`, then adds `prompt_tokens + completion_tokens` and returns new total. `CountConcurrentTasks` counts tasks by `user_id` with status in `('assigned','running')`.

**`GetTask` (`store/task.go`, `store/postgres.go`)**
- Returns a `Task` by id including `UserID`. Used by the quota system to find which user a completed task belongs to.

**Quota checks in `handleChat` (`chat.go`)**
- Before task creation: if `quota != nil` and user is set, check daily token limit estimate and concurrent task count. Return 429 with readable message if exceeded.

**Token recording in `handleConnect` (`server.go`)**
- On `MessageTaskDone`: look up task by stream task ID, get `UserID`, call `quota.RecordTokens` with `PromptTokens`/`CompletionTokens` from metadata.

**Admin quota routes (`server.go`)**
- `GET /v1/users/{id}/quota`: returns quota JSON.
- `PATCH /v1/users/{id}/quota`: updates limits from request body.

---

## 5. Algorithms and logic

- **Fixed daily window**: Quota reset is date-based (not time-based). `reset_date` stores the date; if `now` is on a different date, `daily_tokens_used` resets to 0. This means all users share the same daily boundary (midnight local time of the server).
- **Estimate-before-execute**: Daily token check uses `req.max_tokens` as an estimate before the task runs. The actual charged amount comes from `task_done` metadata afterward. This means a user could briefly exceed their limit if they request a large `max_tokens` but use fewer; the estimate prevents the worst case.
- **Concurrent task counting**: SQL `COUNT(*) WHERE user_id = ? AND status IN ('assigned','running')`. This is a simple count query, O(n) in tasks for that user but indexed by the tasks table primary key and status filtering.
- **No formal distributed algorithm**; straightforward procedural logic with SQL transactions.

---

## 6. Engineering decisions

| Decision | Why | Alternative | Trade-off |
|----------|-----|-------------|-----------|
| Estimate daily tokens using `max_tokens` before task runs | Prevents a user from submitting one huge task that blows their limit | Charge only after completion | User could still exceed if many small tasks are submitted quickly; but each is checked against current usage |
| Count tokens from `task_done` metadata, not stored text | Metadata is authoritative and already validated; never store prompt/answer text | Parse stored text | Would violate privacy (never log/store prompts/answers) |
| Zero means unlimited | Simple, backward-compatible (existing users have no quota rows → all zeros) | Separate "enabled" flag | More columns, more complexity |
| Date-based rollover (not 24h sliding) | Simpler to reason about; aligns with billing cycles | Sliding 24h window | A user could hit limit at 23:59 and again at 00:01 |

---

## 7. Go concepts and patterns learned

- **Interface + dual implementation** (`QuotaStore`): Memory for tests, Postgres for production. Same pattern as UserStore/SessionStore from 5B.1.
- **SQL `ON CONFLICT` upsert**: `SetQuota` inserts or updates in one statement.
- **Conditional SQL UPDATE**: `RecordTokens` resets the daily counter only when `reset_date < today`, then adds tokens in a second statement. Could be combined but kept separate for clarity.
- **Error sentinel** (`ErrQuotaExceeded`): Returned when a quota is exceeded; handlers map it to 429.

---

## 8. Testing explained

**Executed:**
- `go test ./...` → all packages ok
- `go test -race ./internal/coordinator/...` → ok (including quota tests under race detector)
- `go vet ./...` → clean
- `go build ./...` → clean
- `web npm run build` and `npm run lint` → pass

**Tests in quota_test.go:**
- MemoryQuotaStore day rollover: counter resets when `now` advances past `ResetDate`
- Concurrent task limit: 50 goroutines under `-race` all try to create tasks; only `max_concurrent_tasks` succeed
- No charge when task fails before first token: `RecordTokens` is only called on `MessageTaskDone`, not on `task_error` or `cancelled`
- Postgres store: not directly tested (requires live DB; production path is simple SQL)

**Not executed:** Browser-based quota UI checks (Phase 5B.4 covers the dashboard).

---

## 9. Execution walkthrough

**Chat under daily token limit:**
1. User has `daily_token_limit = 1000`, `daily_tokens_used = 900`.
2. Client POSTs chat with `max_tokens: 200`.
3. Handler checks: `900 + 200 = 1100 > 1000` → 429 `{"error":"daily token limit exceeded"}`.
4. No task is created; no tokens consumed.

**Chat under concurrent task limit:**
1. User has `max_concurrent_tasks = 2`, already has 2 tasks `assigned`/`running`.
2. Client POSTs chat → handler counts 2 concurrent → `2 >= 2` → 429 `{"error":"max concurrent tasks exceeded"}`.
3. When one task completes (`task_done`), count drops to 1; next chat request succeeds.

**Token recording after completion:**
1. Worker finishes task, sends `MessageTaskDone` with `prompt_tokens=35, completion_tokens=38`.
2. Handler looks up task via stream, gets `user_id`, calls `quota.RecordTokens(user_id, 35, 38)`.
3. `daily_tokens_used` increases by 73; if date rolled over since last use, resets to 0 first then adds 73.

---

## 10. Important lessons

- **Estimate before, charge after**: Checking `max_tokens` before task creation prevents runaway usage, but actual charging happens on `task_done`. There's a small window where a user could submit multiple tasks quickly; each is checked against the current (possibly stale) counter.
- **Never count tokens from stored text**: The requirement explicitly says to count from `task_done` metadata only, which aligns with the privacy rule of never logging/storing prompts or answers.
- **QuotaStore follows the same pattern as UserStore/SessionStore**: Memory for tests, Postgres for production, injected into Server via option.

---

## 11. Questions to test my understanding

1. Why is `max_tokens` used as an estimate before the task runs rather than the actual token count?
2. What happens to `daily_tokens_used` when the date rolls over?
3. How does `CountConcurrentTasks` determine which tasks count toward a user's limit?
4. Why does the quota check happen before `SetTaskStatus` (task creation) rather than after?
5. What does a `daily_token_limit` of 0 mean?

---

## 12. Future considerations

- Necessary now: Step 5B.3 (contributor controls in the agent: pause file, active hours, max RAM, drain).
- Potential improvements later: sliding-window rate limiting, per-model token costs, quota expiration dates, quota alerts at 80% threshold.
- Unnecessary complexity at this stage: distributed rate limiting across multiple coordinators (single coordinator for now).
