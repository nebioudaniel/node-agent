# Task 007 — Agent client and heartbeat loop (Step 1.8)

## 1. Task overview

**Task name and ID:** task-007-agent-client (project Step 1.8)

**Problem being solved:** The agent must stay registered and keep reporting liveness to the coordinator. `Run` orchestrates: load (or create) an identity, then heartbeat in a loop, reacting to auth failures by re-registering. It must never exit just because the coordinator is down — only `ctx` cancellation stops it. Every request is cancellable via `http.NewRequestWithContext` and the client has a 5s timeout. Until Phase 2, metrics are placeholders (`CPUPercent=0`, `RAMAvailableBytes=RAMTotalBytes`).

**Goal:** Implement `NewClient`, `Register`, `sendHeartbeat`, and `Run` in `internal/agent` per the offline spec.

**Why this task is necessary in the overall project:** Completes the agent side of the platform: registration + liveness loop. Depends on identity (task-006) and backoff (task-005).

**Previous task or dependency:** task-005 (backoff), task-006 (identity).

## 2. Architecture and workflow

```mermaid
flowchart TD
    A[Run ctx] --> B[LoadIdentity]
    B -->|missing| C[Register with Backoff retry]
    B -->|loaded| D[set c.id]
    C --> D
    D --> E[heartbeat loop]
    E --> F[wait interval or ctx.Done]
    F --> G[seq++; build Heartbeat]
    G --> H[sendHeartbeat]
    H -->|success| I[reset attempt; adopt interval]
    H -->|401/404| J[forget identity; DeleteIdentity; re-register]
    H -->|400| K[log Error; keep interval]
    H -->|other| L[log Warn; Backoff wait]
    I --> E
    K --> E
    L --> E
    J --> C
```

## 3. Files changed

| File | Responsibility | What changed |
|---|---|---|
| `internal/agent/client.go` | `Client`, `NewClient`, `Register`, `sendHeartbeat`, `Run`, sentinels | Implemented all functions (were TODO). |
| `docs/with-tasks-explained/task-007-agent-client.md` | This doc | Created. |
| `docs/with-tasks-explained/README.md` | Index | task-007 added. |

## 4. Functions and methods explained

### `func NewClient(base, dataDir string, log *slog.Logger) *Client`

- Sets `http` with `Timeout: 5s`, `heartbeatInterval` default 5s, `log` default if nil.

### `func (c *Client) Register(ctx, token, s) error`

- POST `/v1/workers/register` with `{join_token, specs}` using `http.NewRequestWithContext`.
- On 201 decode `RegisterResponse`, set `c.id`, `SaveIdentity`; else wrapped error.

### `func (c *Client) sendHeartbeat(ctx, hb) (api.HeartbeatResponse, error)`

- POST `/v1/workers/{id}/heartbeat` with `Authorization: Bearer <secret>`.
- 200 decode response; 401 → `ErrUnauthorized`; 404 → `ErrUnknownWorker`; 400 → `errBadRequest`; other → wrapped error.

### `func (c *Client) Run(ctx, token, s)`

- Load identity; if missing register with backoff until success or ctx ends.
- Heartbeat loop: wait interval (select ctx), seq++, build heartbeat, send. Success resets attempt and may shorten interval. 401/404 forgets identity and re-registers. 400 logs Error and keeps interval. Other errors log Warn and wait `Backoff`.

## 5. Algorithms and logic

No formal algorithm beyond retry/backoff. Uses exponential backoff with jitter (task-005) for register and transient heartbeat failures. Cancellable waits use `select` with `ctx.Done()` and `time.NewTimer`.

## 6. Engineering decisions

| Decision | Why | Alternative | Trade-off |
|---|---|---|---|
| `http.NewRequestWithContext` | Cancel aborts in-flight requests | `http.NewRequest` | Slightly more code |
| 5s HTTP timeout | Defense in depth against hung coordinator | No timeout | Extra latency bound |
| `select` with `ctx.Done()` | Cancel returns within 100ms | `time.Sleep` | More verbose |
| Never exit on coordinator down | Edge agent must stay alive | Exit on error | Infinite loop until cancel |
| Separate sentinels for 401/404 | Forget identity and re-register for both | One generic error | Precise branching |
| 400 logs Error, no backoff | Bad payload won't fix by retrying faster | Backoff on 400 | Keeps normal interval |
| Placeholders for metrics | Phase 1 has no real metrics | Skip fields | Wire format valid |
| Conditional interval adoption | Adopt shorter server hint; avoid collapsing a deliberately short interval | Always adopt | May ignore a longer hint in short-interval tests |

## 7. Go concepts and patterns learned

- `context.Context` as first parameter; cancellation via `ctx.Done()`.
- `http.Client{Timeout}` and `http.NewRequestWithContext`.
- `select` with multiple channels; `time.NewTimer` and `defer Stop()`.
- Sentinel errors and `errors.Is`.
- `slog.Logger` injection.
- Pointers and nil checks (`c.id`).
- Goroutine loop with cancellation.

## 8. Testing explained

Tests in `internal/agent/client_test.go`: normal seq, 404 re-register, 500×3 then 200, cancel within 100ms, no identity registers/saves, coordinator down at start, 400 no tight loop.

Commands run:
```
go vet ./...
go test -race ./internal/agent -run TestClient -v
go test -race ./...
```
Result: all `TestClient*` PASS; all packages PASS.

## 9. Execution walkthrough

With no identity: `Run` loads, gets `ErrNoIdentity`, calls `Register` (retries with backoff on failure), saves identity. Then waits `heartbeatInterval`, sends heartbeat seq=1 with `CPUPercent=0`, `RAMAvailableBytes=RAMTotalBytes`. On success resets attempt. On 404 forgets identity and re-registers. On cancel returns within 100ms.

## 10. Important lessons

- Always bind HTTP requests to context for cancellation.
- Never sleep with `time.Sleep` in cancellable loops.
- Treat auth failures as "forget and re-register", transient errors as backoff.
- 400 means our bug: log loudly, don't spin.

## 11. Questions to test my understanding

1. Why does `Run` never exit on coordinator-down, and what stops it?
2. Why `http.NewRequestWithContext` instead of `http.NewRequest`?
3. Why check `ErrUnauthorized` and `ErrUnknownWorker` separately from other errors?
4. Why `CPUPercent=0` and `RAMAvailableBytes=RAMTotalBytes` for now?
5. Why does 400 log at Error level and not backoff?

## 12. Future considerations

- Necessary now: none beyond current.
- Potential improvements later: real CPU/RAM metrics; adopt server interval fully; configurable backoff constants; exponential backoff for register.
- Unnecessary complexity at this stage: observer pattern; persistent queue; circuit breaker.