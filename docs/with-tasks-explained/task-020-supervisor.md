# Task 020 — Runtime Supervisor (Step 3.3)

## 1. Task overview

- **Task ID:** `task-020`
- **Project step:** Phase 3, Step 3.3
- **Problem being solved:** An agent that has a verified model file still needs
  a running `llama-server` bound to a local port. Starting a child process sounds
  simple, but a supervisor must handle: choosing a free port, waiting for the
  server to become healthy, restarting after a crash, and — most importantly —
  never leaving an orphan process behind.
- **Goal:**
  - `Start(ctx, modelPath, name, threads, ctxSize)` launches
    `llama-server -m … --host 127.0.0.1 --port N -c … -t …`.
  - Poll `GET /health` every 500 ms until 200 (120 s timeout) → `ready`.
  - Unexpected exit → `failed`, then restart with backoff, at most 3 crashes.
  - `Stop(timeout)` sends SIGINT to the process group, waits, then SIGKILL.
  - The whole process group is signalled (`Setpgid: true`), so helpers started
    by llama-server are not orphaned.
  - Binary path is configurable for tests and deployment.
- **Why it is necessary in the overall project:** This turns a downloaded model
  file into a callable local inference endpoint. Step 3.4 wires it to task
  execution.
- **Previous task or dependency:** task-019 (verified model files).

## 2. Architecture and workflow

```mermaid
stateDiagram-v2
    [*] --> Stopped
    Stopped --> Loading: Start
    Loading --> Ready: /health = 200
    Loading --> Failed: crash / timeout
    Ready --> Failed: unexpected exit
    Failed --> Loading: restart (crashes < 3)
    Failed --> [*]: crashes = 3
    Loading --> Stopped: ctx cancel / Stop
    Ready --> Stopped: ctx cancel / Stop
    Failed --> Stopped: Stop
```

```mermaid
flowchart TD
    Start --> FreePort[freePort: 127.0.0.1:0]
    FreePort --> Exec[exec llama-server Setpgid]
    Exec --> Wait[goroutine cmd.Wait]
    Wait --> Poll[GET /health every 500ms]
    Poll -->|200| Ready
    Poll -->|exit/cancel/timeout| Handle
    Ready -->|exit| Crash[state failed]
    Ready -->|ctx.Done| Term[terminateGroup]
    Crash --> Backoff
    Backoff -->|crashes < 3| FreePort
    Backoff -->|crashes = 3| Failed
    Term --> Stop[SIGINT, wait, SIGKILL]
```

The supervisor is owned by the agent process. `cmd/agent` constructs it and
defers `Stop`, so every return path (Ctrl+C, HTTP failure, normal exit) cleans
up the child.

## 3. Files changed

| File | Responsibility | What changed |
|---|---|---|
| `internal/agent/runtime/supervisor.go` | New supervisor | `State`, `Supervisor`, `NewSupervisor`, `Start`, `Stop`, lifecycle loop, health polling, process-group termination, backoff, `freePort`. |
| `internal/agent/runtime/supervisor_test.go` | Tests | `TestMain` builds a fake `llama-server`; tests for ready, restart, 3 crashes, Stop, context cancel, validation, free port. |
| `cmd/agent/main.go` | Agent wiring | Added `-llama-server` flag, constructed the supervisor with the agent context, deferred `Stop(5s)`. |
| `docs/with-tasks-explained/task-020-supervisor.md` | This document | Created. |
| `docs/with-tasks-explained/README.md` | Index | Added task 020. |

No model file or real binary is committed. `.gitignore` covers `*.gguf`/`models/`.

## 4. Functions and methods explained

### `type State`

```go
type State string
const (
    StateStopped State = "stopped"
    StateLoading State = "loading"
    StateReady   State = "ready"
    StateFailed  State = "failed"
)
```

A string type keeps logs and JSON-friendly debugging simple while avoiding
magic strings.

### `NewSupervisor(binary string)`

Defaults: `llama-server` binary, `slog.Default()`, a 2 s HTTP client, 500 ms
health interval, 120 s health timeout, 5 s stop grace, 500 ms restart delay.
Tests override the unexported tunables because they are in the same package.

### `State()` / `BaseURL()`

Both take the mutex and return a snapshot. `BaseURL` is
`http://127.0.0.1:<port>` while a process is loading or ready, and `""`
otherwise. Callers use it to send inference requests once `State() == ready`.

### `Start(ctx, modelPath, name, threads, ctxSize)`

1. Validate non-empty model path and positive threads/context.
2. Refuse if already `loading` or `ready`.
3. Derive `runCtx` from the caller's `ctx`, create a `done` channel, store the
   cancel function, set `loading`.
4. Launch `go s.run(...)` and return immediately.

`Start` is intentionally non-blocking: the caller polls `State()`. This keeps
the agent's main loop responsive while a model loads.

### `Stop(timeout)`

1. Store the timeout as `stopGrace` (so the run loop uses it).
2. Cancel the run context.
3. Wait for `done`.
4. Set `stopped`, clear URL/cancel/done.

Cancellation reaches the run loop, which calls `terminateGroup`. `Stop` is
idempotent: after the first call, `cancel` is nil or `done` is already closed.

### `run(ctx, done, spec)`

The loop:

1. Check `ctx`; return if canceled.
2. `freePort()`.
3. Build `exec.Command` with the exact llama-server arguments.
4. `SysProcAttr{Setpgid: true}`.
5. `cmd.Start()`; on error count a crash and retry.
6. Start a goroutine that calls `cmd.Wait()` once.
7. `waitReady` polls `/health`.
8. On ready, set `ready` and wait for either process exit or `ctx.Done()`.
9. On exit/crash, count it, set `failed`, and either restart or fail terminally
   after `maxCrashes`.

`cmd.Wait` runs in exactly one goroutine. `terminateGroup` never calls `Wait`;
it waits on the same channel, so the process is reaped exactly once.

### `waitReady(ctx, baseURL, waitCh)`

Checks `/health` immediately, then every `healthInterval`. It selects on:
context done, process exit, timeout, or the next tick. This means a process that
crashes before becoming ready is detected at once instead of after the 120 s
timeout.

### `healthy(ctx, baseURL)`

A context-aware GET with a 2 s request timeout. Any non-200, transport error, or
timeout means "not ready yet". The response body is drained and closed.

### `terminateGroup(cmd, waitCh)`

Sends `SIGINT` to `-pid` (the whole process group), waits up to `stopGrace` for
the wait channel, then sends `SIGKILL` to the group and waits again. This is the
Unix "ask nicely, then force" pattern.

### `waitRestart(ctx, crashes)`

Exponential delay: `restartDelay * 2^(crashes-1)`, capped at 5 s, cancelable by
context. It reuses the idea from `internal/agent.Backoff` but stays local to
avoid an import cycle once the agent package imports `runtime`.

### `freePort()`

Listens on `127.0.0.1:0`, reads the assigned port, and closes the listener. There
is a small TOCTOU window before the child binds; acceptable for this project and
documented.

### `cmd/agent` wiring

`-llama-server` (default `llama-server`) selects the binary. The supervisor is
constructed with the agent context and `defer supervisor.Stop(5s)` guarantees it
is torn down on every exit path. Step 3.4 will call `Start` when it needs a
model.

## 5. Algorithms and logic

### Lifecycle state machine

`Stopped → Loading → Ready`, with `Failed` as a crash state that either returns
to `Loading` (retry) or stays `Failed` (terminal). Cancellation from any active
state goes to `Stopped`.

**Important subtlety:** `Failed` is set transiently after every crash, including
crashes that will be retried. A caller that wants "terminal failure" must wait
for three crashes or for the supervisor to stop retrying. This is exactly what
the three-crash test had to account for (see section 8).

### Health polling

Poll interval 500 ms, overall timeout 120 s. Each probe has its own 2 s request
timeout so one hung connection cannot consume the whole budget. Complexity is
O(timeout / interval) probes.

### Restart policy

At most 3 crashes. Delays: 500 ms, 1 s, 2 s (test values use 20–100 ms). After
the third crash, `Failed` is terminal. This bounds the damage of a binary that
can never start.

### Process-group cleanup

`Setpgid: true` makes the child a process-group leader. Signaling `-pid`
delivers to llama-server and any subprocesses it spawned. Without this, killing
only the direct child could leave GPU helper processes behind.

## 6. Engineering decisions

| Decision | Why we chose it | Alternative | Trade-off |
|---|---|---|---|
| Non-blocking `Start` + pollable `State` | The agent main loop must stay responsive while a model loads. | Block Start until ready. | Callers must poll. |
| `Setpgid` + signal `-pid` | Guarantees the whole tree dies, not just the parent. | Signal only `cmd.Process`. | Unix-specific. |
| SIGINT then SIGKILL | Gives llama-server a chance to release GPU memory cleanly. | SIGKILL immediately. | Worst case waits `stopGrace`. |
| One `cmd.Wait` goroutine, shared `waitCh` | Avoids double-reaping and race conditions. | Wait in several places. | All exit paths must use the channel. |
| Poll `/health`, not just the port | A listening socket is not the same as a loaded model. | TCP connect check. | Adds up to one interval of latency. |
| 3-crash cap | Prevents a broken binary from restarting forever. | Unlimited restarts. | A transient environment problem can exhaust the budget. |
| Per-attempt free port | A crashed attempt releases its port; a fresh one avoids conflicts. | Reuse one port. | Port can change across restarts; `BaseURL` reflects it. |
| Local backoff helper | Avoids a future import cycle (`agent` → `runtime`). | Import `agent.Backoff`. | Small duplication. |

## 7. Go concepts and patterns learned

- **`os/exec` lifecycle:** `Start`, `Wait`, `Process`, `ExitError`. `Wait` must
  be called once.
- **Process groups:** `syscall.SysProcAttr{Setpgid: true}` and
  `syscall.Kill(-pid, sig)`.
- **Signals:** `SIGINT` for graceful shutdown, `SIGKILL` as the last resort.
- **Context propagation:** the run context is derived from the caller's context;
  cancelling the parent stops the child.
- **Goroutine + buffered channel:** `waitCh := make(chan error, 1)` lets the
  `Wait` goroutine report once without blocking if nobody is listening yet.
- **Mutex-protected snapshots:** `State()`/`BaseURL()` never expose mutable
  internals.
- **HTTP health checks with per-request timeouts:** a hung server cannot stall
  the poller.
- **State machine as string constants:** easy to log and test.

## 8. Testing explained

`TestMain` writes a small fake `llama-server` Go program to a temp module, builds
it once, and uses it for every supervisor test. The fake parses the real flags,
serves `/health`, and changes behaviour via `FAKE_LLAMA_MODE`:

| Mode | Behaviour |
|---|---|
| `ready` | `/health` returns 200 immediately and the process stays up |
| `slowready` | `/health` returns 503 for 700 ms, then 200 |
| `crash` | exits immediately |
| `crash-once` | exits on the first run, then stays up (marker file) |

It also writes its PID and appends it to a start-count file, so tests can prove a
restart happened and that the old process is gone.

| Test | Proves |
|---|---|
| `TestSupervisorLoadingToReady` | State is `loading` immediately after Start; becomes `ready`; BaseURL is `127.0.0.1`; `/health` is 200; Stop → `stopped`. |
| `TestSupervisorRestartsAfterCrash` | A crash triggers a second start with a different PID; the restarted process becomes ready. |
| `TestSupervisorFailsAfterThreeCrashes` | Exactly 3 starts happen, then terminal `failed`. |
| `TestSupervisorStopLeavesNoProcess` | The PID is alive before Stop and gone afterwards. |
| `TestSupervisorContextCancelStopsProcess` | Cancelling the parent context stops the child and reaches `stopped`. |
| `TestSupervisorStartValidation` | Empty path, zero threads, and zero context are rejected. |
| `TestFreePort` | The returned port can be bound. |

The three-crash test initially failed because it observed the *transient*
`failed` state after the first crash. It was fixed to wait for the third start
before asserting terminal failure. This is a real property of the design, not a
test workaround.

### Commands and real results

```text
$ go vet ./internal/agent/runtime
VET_EXIT=0
$ go test -race -count=1 -v ./internal/agent/runtime
--- PASS: TestSupervisorLoadingToReady (2.32s)
--- PASS: TestSupervisorRestartsAfterCrash (0.19s)
--- PASS: TestSupervisorFailsAfterThreeCrashes (0.13s)
--- PASS: TestSupervisorStopLeavesNoProcess (0.07s)
--- PASS: TestSupervisorContextCancelStopsProcess (0.08s)
--- PASS: TestSupervisorStartValidation (0.00s)
--- PASS: TestFreePort (0.00s)
PASS
ok  	node-agent/internal/agent/runtime	7.037s
```

```text
$ go test -race -count=3 ./internal/agent/runtime
ok  	node-agent/internal/agent/runtime	9.345s
TEST_EXIT=0
```

`TestSupervisorLoadingToReady` took ~2.3 s on this machine because the system load
average was 10–21 (a Homebrew build was running) and the fake binary took ~1.7 s
to start listening. The test's 15 s health timeout absorbs this; the logic is
unchanged.

### Real llama-server check

The optional real check was **not run**: `llama-server` is not installed on this
machine yet (the Homebrew build was still running), so the condition "llama-server
and a model file exist" was not met. The model file was present, but without the
binary there was nothing to start. This check is left to the user once
`llama-server` is installed.

## 9. Execution walkthrough

1. The agent calls `Start(ctx, "/models/tiny.gguf", "tiny", 4, 4096)`.
2. `State()` is `loading`. `freePort()` returns 49321.
3. The supervisor execs
   `llama-server -m /models/tiny.gguf --host 127.0.0.1 --port 49321 -c 4096 -t 4`
   in its own process group.
4. It polls `http://127.0.0.1:49321/health` every 500 ms.
5. The model finishes loading; `/health` returns 200; `State()` becomes `ready`
   and `BaseURL()` returns the URL.
6. If the process crashes, `State()` becomes `failed`, the supervisor waits
   500 ms, starts a new process on a new port, and returns to `loading`.
7. After three crashes it stays `failed`.
8. On Ctrl+C, the agent's context is canceled; the supervisor sends SIGINT to
   the group, waits up to 5 s, then SIGKILLs. The agent exits with no
   llama-server left behind.

## 10. Important lessons

- A child process is not cleanly owned until it is in its own process group and
  you signal the group.
- `cmd.Wait` must be called exactly once; sharing one `waitCh` prevents
  double-reap bugs.
- "Listening" is not "ready". Poll the actual health endpoint.
- A transient failure state and a terminal failure state can share the same
  value; document which is which.
- Make restart limits explicit; unbounded restarts can mask a permanent fault.
- Always give tests a fake binary instead of requiring the real one.

## 11. Questions to test my understanding

1. Why does `Start` return before the model is ready, and how does a caller know
   when it is?
2. What would break if `cmd.Wait` were called both in `run` and in
   `terminateGroup`?
3. Why is `Setpgid: true` important, and what does `Kill(-pid, SIGINT)` do
   differently from `Kill(pid, SIGINT)`?
4. Why is the health timeout separate from the per-request HTTP timeout?
5. Why is `StateFailed` observed transiently during retries, and how should a
   caller detect a terminal failure?

## 12. Future considerations

- **Necessary now:** Step 3.4 calls `Start`/`Stop` and uses `BaseURL` for
  inference requests.
- **Later:** capture llama-server stderr into a rotating log, expose restart
  counts/metrics, add per-model resource limits (`min_ram_bytes`), and support
  graceful model switching without dropping in-flight requests.
- **Unnecessary at this stage:** a full process-manager daemon, cgroups, or
  cross-platform signal handling. The target is macOS/Linux agents.
