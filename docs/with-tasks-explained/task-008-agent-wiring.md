# Task 008 — Wire the agent to the coordinator (Step 1.9)

## 1. Task overview

**Task name and ID:** task-008-agent-wiring (project Step 1.9)

**Problem being solved:** Steps 1.6–1.8 built the pieces — identity persistence, backoff, and a coordinator client — but nothing in `cmd/agent/main.go` used them. The binary only served local `/health` and `/specs` endpoints. It also had two bugs: it never called `flag.Parse()` (so `-listen` and `-name` were silently ignored) and it exited with status `0` when the HTTP server failed (so a port clash looked like success).

**Goal:** Wire the agent end to end: parse flags (with env fallbacks), collect specs once (with `-name` override), start the local HTTP server and `client.Run` side by side on one root context, and shut both down cleanly on SIGINT/SIGTERM. `main` owns the exit code: `1` on a server failure, `0` on a clean signal shutdown.

**Why this task is necessary in the overall project:** This is the first step where an agent actually registers with a coordinator and keeps sending heartbeats. It turns the isolated packages into a running distributed system.

**Previous task or dependency:** task-005 (backoff), task-006 (identity), task-007 (agent client). Design packet: `docs/offline/step-1.9-wiring.md`.

---

## 2. Architecture and workflow

```mermaid
flowchart TD
    A[flag.Parse] --> B[flags with env fallback<br/>-coordinator TC_COORDINATOR<br/>-token TC_TOKEN<br/>-data-dir UserConfigDir/team-compute-agent]
    B --> C[specs.Collect + -name override]
    C --> D[local HTTP server 8081-8083<br/>goroutine ListenAndServe]
    C --> E[agent.NewClient]
    E --> F[go client.Run rootCtx, token, specs<br/>WaitGroup]
    D --> G{select}
    F --> G
    G -->|SIGINT/SIGTERM| H[ctx cancelled]
    G -->|server error| I[exitCode=1; stop ctx]
    H --> J[stop: restore default signals]
    I --> J
    J --> K[srv.Shutdown 5s timeout]
    K --> L[wg.Wait for Run]
    L --> M[main returns exitCode]
```

One root context from `signal.NotifyContext` is shared by both long-lived
goroutines. The local server and the heartbeat loop stop on the same signal.

---

## 3. Files changed

| File | Responsibility | What changed |
|---|---|---|
| `cmd/agent/main.go` | Process entry point | Added `flag.Parse()`, `-coordinator`/`-token`/`-data-dir`, standalone WARN, root context, `WaitGroup`, server-error channel, clean shutdown order, exit codes. |
| `cmd/agent/main_test.go` | Unit test | **New.** `TestEnvDefault` for the env-fallback helper. |
| `.gitignore` | Ignore rules | Replaced blanket `/docs` with `/docs/*` plus negations for `docs/offline/` and `docs/with-tasks-explained/`. |
| `docs/offline/step-1.9-wiring.md` | Design packet | **New.** Created before implementation (coach mode). |
| `docs/with-tasks-explained/task-008-agent-wiring.md` | This doc | **New.** |
| `docs/with-tasks-explained/README.md` | Index | task-008 row. |

---

## 4. Functions and methods explained

### `func main()`

Calls `run()` and only calls `os.Exit` when the returned code is non-zero.
`os.Exit` is deliberately in `main`, **not** in a goroutine: all `defer`s inside
`run()` have already executed by the time `main` exits.

### `func envDefault(key, fallback string) string`

Returns `os.Getenv(key)` when non-empty, otherwise `fallback`. Used as the
*flag default*, which gives precedence for free: explicit flag > env > fallback.
Treating an empty env var as unset avoids surprising `TC_TOKEN=""` behaviour.

### `func run() int`

- Registers flags, computes the `os.UserConfigDir()/team-compute-agent` default,
  then calls `flag.Parse()`.
- Sets the slog default logger.
- Fails with exit `1` if no data dir can be determined.
- Logs a `WARN` when `-coordinator` is empty (standalone mode).
- Collects specs once, applies `-name`; builds a separate live `collect` closure
  for `/specs`.
- Starts the HTTP server goroutine; sends non-`ErrServerClosed` errors to a
  buffered channel.
- Creates the root context and `WaitGroup`; starts `client.Run` only when a
  coordinator is configured.
- `select`s on `ctx.Done()` or `serverErr`, calls `stop()` eagerly, shuts the
  server down with a 5s timeout, waits for `Run`, and returns the exit code.

---

## 5. Algorithms and logic

No formal algorithm. The important logic is the shutdown sequence:

1. Signal or server error unblocks the `select`.
2. `stop()` cancels the root context and restores default signal handling
   (second Ctrl+C force-kills).
3. `srv.Shutdown` gets a 5s budget to finish in-flight local requests.
4. `wg.Wait()` waits for `Run` to return, so no goroutine is cut off mid-request.
5. `run` returns `0` (signal) or `1` (server error); `main` exits accordingly.

The `select` is also what prevents a failed bind from looking like a clean exit:
the error travels over a channel to `main` instead of calling `os.Exit(0)` in
the goroutine.

---

## 6. Engineering decisions

| Decision | Why we chose it | Alternative | Trade-off |
|---|---|---|---|
| Flag default = env value | Flag > env > default with no precedence code | Read env after parse and merge manually | Env var appears in `-h` output |
| Standalone WARN instead of fail-fast | Agent still serves useful local endpoints; loud WARN + empty worker list is the signal | Exit when `-coordinator` empty | A typo produces a running-but-unregistered agent |
| Server error over channel | `main` owns exit code; no `os.Exit` in goroutine | `os.Exit(1)` in goroutine | Slightly more plumbing |
| `sync.WaitGroup` | Smallest correct way to wait for one goroutine | `done` channel | Must `Add` before `go` |
| Eager `stop()` + `defer stop()` | Second Ctrl+C can force-kill a hung shutdown | Only `defer stop()` | `stop` called twice (idempotent) |
| 5s `Shutdown` timeout | Bounds graceful shutdown | Unbounded | A very slow request is cut off |
| Specs snapshot for `Run`, live closure for `/specs` | Heartbeat only needs totals; `/specs` should be current | Re-collect every heartbeat | Two code paths |
| `os.UserConfigDir()` default | Cross-platform config location | `$HOME`/relative dir | Function can fail (handled) |

---

## 7. Go concepts and patterns learned

- `flag.Parse()` is mandatory; registering a flag does nothing without it.
- Flag defaults can encode env fallback (`flag.String(name, os.Getenv(...), ...)`).
- `signal.NotifyContext` turns signals into context cancellation; `stop()` both
  cancels and restores default signal behaviour.
- `sync.WaitGroup`: `Add` before `go`, `Done` in a defer, `Wait` after cancel.
- Buffered channel (`make(chan error, 1)`) so the server goroutine never blocks.
- `select` on two channels for "whichever happens first".
- `os.Exit` in `main` only: deferred cleanup in `run()` still executes.
- `context.WithTimeout` for bounded shutdown; `defer cancel()`.
- `errors.Is(err, http.ErrServerClosed)` distinguishes normal shutdown.
- Gitignore negation: `/docs/*` + `!/docs/offline/` re-includes a subdirectory.

---

## 8. Testing explained

**Unit test:** `TestEnvDefault` proves env value wins over fallback and an empty
env value falls back.

**Commands actually run:**

```bash
go vet ./...                     # exit 0
go test -race -count=3 ./...     # all packages ok, exit 0
go test ./cmd/agent -v           # TestEnvDefault PASS
```

**Manual run (real processes):**

- Coordinator on `127.0.0.1:9090`; lab-a/b/c on 8081/8082/8083 with
  `/tmp/tc-a`, `/tmp/tc-b`, `/tmp/tc-c`.
- All three appeared `online`.
- `SIGINT` to lab-b: `online` → `stale` at ~15s → `offline` at ~45s, logged by
  the coordinator sweeper.
- Restart lab-b with the same `-data-dir`: same `worker_id`
  (`wrk_ebdc23c2e07a`), still exactly 3 workers, transition `offline → online`.
- `SIGINT` mid-run: exit code `0`, 0 seconds, no goroutine stack trace.
- Second agent on an occupied port: exit code `1`, log
  `bind: address already in use`.
- Standalone (no `-coordinator`): WARN logged, `/health` served, exit `0`.

**Cleanup:** test PIDs killed; `pgrep -x coordinator` empty; ports 8081–8083
and 9090 free. (`pgrep -x agent` still shows a pre-existing agent on port 8080
that was not started by this test.)

---

## 9. Execution walkthrough

Start lab-a with `-coordinator http://127.0.0.1:9090` and `-data-dir /tmp/tc-a`:

1. `flag.Parse` reads the flags; `specs.Collect` runs once and `-name` sets
   `Hostname=lab-a`.
2. The local server starts on 8081; `Run` starts with the root context.
3. `LoadIdentity("/tmp/tc-a")` returns `ErrNoIdentity`, so `Register` posts
   `/v1/workers/register`; the coordinator returns `wrk_…` + secret, which is
   saved to `/tmp/tc-a/identity.json` (mode 0600).
4. After the 5s interval the first heartbeat is sent; the coordinator stamps
   `LastSeen`, status becomes `online`.
5. On Ctrl+C, `ctx` cancels; `Run` returns; `srv.Shutdown` finishes in-flight
   requests; `wg.Wait` returns; `main` exits `0`.
6. On restart with the same data dir, `LoadIdentity` succeeds, no register call
   happens, and the same `worker_id` comes back `online`.

---

## 10. Important lessons

- A flag that is registered but never parsed is invisible: `-listen` was a
  no-op until this step.
- Exit codes are part of the interface: `os.Exit(0)` on failure breaks scripts
  and hides port clashes.
- Clean shutdown needs all three: cancel, bounded `Shutdown`, and **waiting**
  for the other goroutine.
- `os.Exit` in a goroutine skips defers and kills in-flight work; return and let
  `main` decide.
- One root context shared by every long-lived goroutine is what makes
  single-signal shutdown possible.
- Gitignore directory rules need negation on the directory itself, not just its
  files.

---

## 11. Questions to test my understanding

1. What exactly breaks if `flag.Parse()` is omitted, and why do `-coordinator`
   and `-token` still "work" without it?
2. Why is the server error sent over a channel instead of calling `os.Exit(1)`
   in the goroutine?
3. What happens if `Run` is started with `context.Background()` instead of the
   root context, and where does the program hang?
4. Why is `wg.Wait()` after `srv.Shutdown`, and what would be lost by removing
   it?
5. Why does restarting lab-b with the same `-data-dir` keep the worker ID, and
   what would change if the coordinator were restarted too?

## 12. Future considerations

- **Necessary now:** none; Step 1.9 is complete.
- **Later:** refresh specs periodically; real CPU/RAM metrics (Phase 2);
  validate the join token on the coordinator (Step 1.10); explicit
  `-standalone` flag; TLS; configurable shutdown timeout; persistent registry
  so coordinator restarts don't orphan workers.
- **Unnecessary at this stage:** service managers, config files, hot reload,
  metrics exporters, or a full dependency-injection container.