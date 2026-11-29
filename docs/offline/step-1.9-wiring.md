# Step 1.9 — Wire the agent and run three for real (design packet)

> **COACH MODE.** This is a design + learning document only. **You write the
> changes in `cmd/agent/main.go`; I do not implement anything here.**
> Do not start Step 1.10 from this document.
>
> After you implement and the suite is green, we add
> `docs/with-tasks-explained/task-008-agent-wiring.md` (index entry in
> `docs/with-tasks-explained/README.md`) — nothing is documented as a *task*
> until it actually exists in code.

**Status:** design only — `cmd/agent/main.go` NOT modified by me.
**Pre-check run:** `git status` clean, `go vet ./...` clean,
`go test -race ./...` all packages `ok`.

---

## 1. Design: how main wires everything together

Everything below happens inside `main()` in `cmd/agent/main.go`, in this
order:

```mermaid
flowchart TD
    A[flag.Parse] --> B[flags with env fallback<br/>-coordinator TC_COORDINATOR<br/>-token TC_TOKEN<br/>-data-dir default UserConfigDir/team-compute-agent]
    B --> C{specs.Collect}
    C -->|error| D[log clear error + os.Exit non-zero]
    C -->|ok| E[apply -name override to Hostname]
    E --> F[build collect closure for local HTTP server<br/>same -name override]
    F --> G[local HTTP server NewHandler collect<br/>goroutine ListenAndServe<br/>ports 8081-8083]
    G --> H[signal.NotifyContext root ctx<br/>os.Interrupt + syscall.SIGTERM]
    H --> I[agent.NewClient coordinator, dataDir, logger]
    I --> J[go client.Run rootCtx, token, specs<br/>1 heartbeat goroutine]
    J --> K[wait for signal]
    K --> L[cancel root ctx<br/>stop notify first]
    L --> M[srv.Shutdown with 5s timeout]
    L --> N[wait for Run to return]
```

**One root context.** There is exactly **one** context in the program: the one
returned by `signal.NotifyContext`. It is handed to *both* `srv.Shutdown`'s
timing story (implicitly — shutdown follows the cancel) and to
`client.Run`. Both the local HTTP server and the heartbeat loop must stop on
the *same* signal. If you give `Run` a fresh `context.Background()`, nothing
can ever stop it: main would cancel the root ctx, `Run` would keep
heartbeating, and `wg.Wait()` would hang forever.

**Why `go client.Run(...)` and not a plain call.** `Client.Run` is a
forever-loop: it only returns when `ctx` is cancelled (it has no error return
and no exit path on coordinator trouble — that is deliberate, Step 1.8). If
you called it synchronously you would block on the first line and never reach
`<-ctx.Done()`, never shut the server down, never exit cleanly. So: launch it
in a goroutine, register it for waiting (see §2), then fall through to the
wait/shutdown sequence.

**One `specs.Specs` snapshot for `Run`.** `specs.Collect()` reads hostname,
CPU info and virtual memory. Collect **once**, apply the `-name` override, and
pass that value into `Run`. It only needs `TotalRAM` for the Phase-1
placeholder heartbeat and `Hostname` is fixed at start, so re-collecting every
5s would be wasted work.

**The local HTTP server keeps its own live `collect` closure.** The existing
closure in `main` re-runs `specs.Collect()` on every `/specs` request so the
endpoint always answers with current data. Keep it, and apply the same `-name`
override inside it (today's code already does). So there are two consumers of
specs with deliberately different freshness: **`Run` = snapshot, `/specs` =
live**.

**Two independent goroutines, one main.** The local server goroutine and the
`Run` goroutine are both children of main. Main's only jobs are: parse flags,
read the signal, cancel, shut down, and wait.

---

## 2. Shutdown order (SIGINT / SIGTERM)

The correct sequence on the first signal:

1. **Cancel the root context.** This is the *only* way `Run` stops. Every
   wait inside `Run` is `select { ctx.Done / timer }`, and every HTTP request
   it makes is built with `http.NewRequestWithContext`, so cancellation
   aborts an in-flight heartbeat instead of waiting out the 5s client
   timeout. Cancelling also unblocks `<-ctx.Done()` in main.
2. **Restore default signal behaviour.** Call the `stop()` returned by
   `signal.NotifyContext` right after the first signal arrives (keep the
   `defer stop()` too — it covers the early-return paths). After `stop()`, a
   second Ctrl+C falls back to Go's default behaviour and force-kills the
   process. That is your escape hatch if shutdown ever hangs.
3. **`srv.Shutdown(ctx)` with a 5s timeout.** Stops accepting *new*
   connections and waits for in-flight `/specs` and `/health` requests to
   finish. Bounded by the timeout so a stuck request cannot hang the process.
4. **Wait for `Run` to return.** After cancelling, main must not return
   until the heartbeat goroutine has finished. Use a `sync.WaitGroup`
   (Add before you start it, Done inside the goroutine's deferred cleanup,
   Wait after cancelling) or a `done` channel the goroutine closes on exit.

**Why waiting matters.** If main returns while `Run` is mid-request, the
process exits the instant main returns: the goroutine is *cut off
mid-flight*. The in-flight `POST /v1/workers/{id}/heartbeat` is dropped, and
the process dies while the runtime still thinks work is happening. It looks
fine in this small program and turns into a real bug the moment `Run` does
something with side effects (writing a file, flushing a buffer). Waiting is
the discipline that keeps "clean shutdown" honest — same reason the
coordinator already waits for `srv.Shutdown`.

**Why `Run` must not call `os.Exit`.** Three reasons:

- **`os.Exit` runs no `defer`s.** `defer stop()`, `defer cancel()` and main's
  cleanup would all be skipped, and any deferred release inside `Run`'s
  callers would silently vanish.
- **`os.Exit` in `Run` would kill the local HTTP server too**, bypassing
  `srv.Shutdown` — exactly the dropped-request problem above.
- **A library function that kills the process is untestable.** `Run` already
  has unit tests (`TestClient*`); if it called `os.Exit`, `go test` would
  die instead of reporting a failure. `Run` *returns*; `main` decides the
  exit code.

> Same lesson applies to the existing `os.Exit(0)` inside the ListenAndServe
> goroutine: it skips every defer, and it reports **success** while the
> process actually failed (e.g. port already in use). Use a non-zero status
> there, or better: record the error and let main return non-zero.

---

## 3. Flags to add and the empty-`-coordinator` decision

| Flag | Env var | Default | Meaning |
|---|---|---|---|
| `-coordinator` | `TC_COORDINATOR` | value of the env var (empty if unset) | base URL of the coordinator, e.g. `http://127.0.0.1:9090` |
| `-token` | `TC_TOKEN` | value of the env var (empty if unset) | join token sent as `join_token` |
| `-data-dir` | — | `os.UserConfigDir()/team-compute-agent` | where `identity.json` lives (per-agent!) |
| `-listen` | — | `127.0.0.1:8080` | local HTTP server (already exists) |
| `-name` | — | `""` | hostname override (already exists) |

**Precedence:** explicit flag > env var > default. This comes for free from
setting the *flag's default* to the env value: `flag.Parse` only overwrites
when the flag is actually present on the command line.

**`-data-dir` default is fallible.** `os.UserConfigDir()` returns
`(string, error)`, so the default must be computed *before* registering the
flag. If it errors (no `$HOME`, broken env) log a clear message and exit
non-zero: without a config dir we cannot persist identity, and identity is
the whole point of this step. On macOS it resolves to
`~/Library/Application Support/team-compute-agent`.

### Decision: what if `-coordinator` is empty?

**Options:**

| Option | Behaviour | For | Against |
|---|---|---|---|
| **A. Fail fast** | log error naming both the flag and the env var, `os.Exit(non-zero)` | a typo'd/missing URL is caught at *startup*, not discovered hours later when the coordinator's worker list is empty | also kills the local `/specs` + `/health` server, which is useful on its own |
| **B. Run standalone** | start the local HTTP server, skip `client.Run`, log a loud `WARN` | the agent still has a second, coordinator-independent job (local specs endpoints); debugging `/specs` never requires a coordinator | a typo'd URL now produces a *running process that never registers* — a silent failure an operator may not notice |

**Recommendation: Option B — run standalone, but warn loudly.**

Why: the agent has **two** responsibilities (local specs server + coordinator
client). Missing config only breaks the second one, so crashing throws away
the first for no benefit. The downside of B — silent misconfiguration — is
bounded: emit a `WARN` on every start that names `-coordinator` and
`TC_COORDINATOR` explicitly, and the operational signal for "my agent isn't
registered" is an *empty worker list* on the coordinator, which is exactly
what a `WARN` at boot tells you to check. Reserve fail-fast for config without
which the process cannot do *any* useful work.

Concretely: **if `-coordinator` is empty, log `WARN … running standalone,
heartbeats disabled`, start the local server, do not start `Run`. If it is
set, start `Run`.** If you later want production-grade strictness, add an
explicit `-standalone` escape hatch and fail fast by default (listed under
future work, not now — one flag today is enough).

**Honest note:** today's coordinator does **not** validate the join token
(`handleRegister` reads `JoinToken` but never checks it), so any `-token`
value works for this lab. Send it anyway so the wire shape
(`api.RegisterRequest{JoinToken, Specs}`) is already correct when real join
auth lands in Step 1.10.

---

## 4. Go concepts first (tiny, unrelated examples)

### `flag` package with an env fallback

A flag is a *pointer to a value*. `flag.String` returns `*string`, `flag.Int`
an `*int`. You dereference it (`*name`) **after** `flag.Parse()`.

```go
// Tiny unrelated example: a greeting that can be overridden 3 ways.
greeting := flag.String("greeting", os.Getenv("GREETING"), "message to print")
flag.Parse()                       // WITHOUT this, *greeting stays at the default
fmt.Println("hello,", *greeting)
```

* `GREETING=hi ./prog -greeting yo` → prints `hi`? **No → `yo`.** The flag wins,
  because `flag.Parse` only writes when the flag is present.
* `GREETING=hi ./prog` → `hi`. Env provided the default.
* `./prog` → empty default.

**Critical gotcha in this repo:** `cmd/agent/main.go` registers flags but
**never calls `flag.Parse()`**, so `-listen` and `-name` are silently ignored
right now. Wiring Step 1.9 must add it, or every new flag is decoration.

### `sync.WaitGroup`

A counter that blocks `Wait()` until it reaches zero. Three goroutines, three
prints:

```go
var wg sync.WaitGroup
for _, ch := range []string{"a", "b", "c"} {
    wg.Add(1)              // increment BEFORE starting (or inside main)
    go func(s string) {
        defer wg.Done()     // decrement when finished
        fmt.Println(s)
    }(ch)
}
wg.Wait()                  // blocks until all three called Done
```

Rules: `Add` before the goroutine runs; `Done` in a `defer` (so panics or
early returns still decrement); `Wait` in the goroutine that must outlive
them. Forgetting `Add` before `go` is a classic data race — `-race` will
usually catch it.

### `signal.NotifyContext`

Wraps OS signal delivery into a `context.Context`: the first signal cancels
the context, which every `select`/request built on it notices at once.

```go
// Tiny unrelated example: exit cleanly on first SIGINT.
ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
defer stop()               // unregisters the signal handler; safe on all paths
<-ctx.Done()               // returns when Ctrl+C arrives
fmt.Println("bye")
```

Unlike a raw `signal.Notify` channel you don't have to drain a channel or
call `signal.Stop` in every branch — cancellation *is* the notification.

### `defer stop()`

`signal.NotifyContext` returns `(ctx, stop)`. While `stop` has not been
called, Go's default SIGINT behaviour is **replaced** — Ctrl+C no longer
kills the process; it only cancels `ctx`. Consequences:

* `defer stop()` guarantees the handler is unregistered even on early return.
* Calling `stop()` **eagerly, right after `<-ctx.Done()`** restores default
  behaviour so a *second* Ctrl+C hard-kills a hung shutdown.

`defer cancel()` (for a `context.WithTimeout`) has the same shape: the timer
must be released or the runtime keeps a timer alive until GC.

---

## 5. Algorithm (plain English — no solution code)

1. Register all flags (`-listen`, `-name` already exist; add `-coordinator`,
   `-token`, `-data-dir`), with `-coordinator` and `-token` defaulting to
   their env vars and `-data-dir` defaulting to
   `os.UserConfigDir()/team-compute-agent` computed first (exit non-zero with
   a clear message if the config dir cannot be determined).
2. Call `flag.Parse()`.
3. Build the default slog logger writing text lines to stderr (already there).
4. If `-coordinator` is empty: log a `WARN` naming both the flag and the env
   var, and remember that this is **standalone mode** (no `Run` later).
5. Call `specs.Collect()`. On error: log a clear message and exit non-zero —
   a failed collect means `RAMTotalBytes` is 0, and `Heartbeat.Validate`
   rejects that, so the agent could never send a legal heartbeat.
6. Apply `-name` if it is non-empty: overwrite the collected `Hostname`.
7. Keep the existing `collect` closure (it re-collects per request and
   applies the same `-name` override) and use it for the local handler.
8. Create the local `http.Server` on `-listen` with `server.NewHandler(collect)`
   and start `ListenAndServe` in a goroutine. Treat anything that is not
   `http.ErrServerClosed` as a failure and make it visible with a **non-zero**
   exit status (not `os.Exit(0)`).
9. Create the root context with `signal.NotifyContext(context.Background(),
   os.Interrupt, syscall.SIGTERM)` and `defer stop()`.
10. Prepare a `sync.WaitGroup` (or a done channel) for the heartbeat
    goroutine.
11. **Only if `-coordinator` is non-empty:** construct the client with
    `NewClient(coordinatorURL, dataDir, logger)`, mark the WaitGroup, and
    launch `go client.Run(rootCtx, token, specs)` with the deferred counter
    decrement inside the goroutine.
12. Block on `<-ctx.Done()` (the signal).
13. Call `stop()` eagerly so a second Ctrl+C force-kills.
14. Create a shutdown context with a 5s timeout and call `srv.Shutdown` on
    it; log any error.
15. Cancel the root context (the signal already did) and **wait** for the
    `Run` goroutine to return.
16. Log a final "agent stopped" line and return from `main` (exit status 0).

---

## 6. Manual test plan — three agents for real

### 6.1 Build and clean

```bash
cd ~/Desktop/node-agent
make build                                  # bin/coordinator + bin/agent
# or explicitly:
# go build -o bin/coordinator ./cmd/coordinator
# go build -o bin/agent ./cmd/agent

rm -rf /tmp/tc-a /tmp/tc-b /tmp/tc-c        # three SEPARATE data dirs
```

**Never share a `-data-dir`.** Identity is one file per agent; a shared dir
means two processes `SaveIdentity` to the same path (temp+rename races) and
both send heartbeats as one worker ID.

### 6.2 Terminal 1 — coordinator

```bash
./bin/coordinator -addr 127.0.0.1:9090
```

Leave it running for the whole test — the registry is **in-memory**, so
restarting it forgets every worker and forces a re-register (new worker ID).

### 6.3 Terminals 2, 3, 4 — three agents (flag form)

```bash
# lab-a
./bin/agent -listen 127.0.0.1:8081 -name lab-a \
  -coordinator http://127.0.0.1:9090 -token dev-token \
  -data-dir /tmp/tc-a

# lab-b
./bin/agent -listen 127.0.0.1:8082 -name lab-b \
  -coordinator http://127.0.0.1:9090 -token dev-token \
  -data-dir /tmp/tc-b

# lab-c
./bin/agent -listen 127.0.0.1:8083 -name lab-c \
  -coordinator http://127.0.0.1:9090 -token dev-token \
  -data-dir /tmp/tc-c
```

Env form (proves the env fallback works — flag still overrides env):

```bash
TC_COORDINATOR=http://127.0.0.1:9090 TC_TOKEN=dev-token \
  ./bin/agent -listen 127.0.0.1:8081 -name lab-a -data-dir /tmp/tc-a
```

Each agent also serves its own local endpoints:

```bash
curl -s localhost:8081/health   # {"status":"ok"}
curl -s localhost:8082/specs    # {"hostname":"lab-b",...}
```

### 6.4 The watch command

With `jq`:

```bash
watch -n1 'curl -s localhost:9090/v1/workers | jq -r ".[] | [.id,.hostname,.status,.last_seen] | @tsv"'
```

Without `jq` (raw JSON every second):

```bash
watch -n1 'curl -s localhost:9090/v1/workers'
```

Also watch the coordinator's terminal: the sweeper logs one line per
transition — `worker status transition … from=<prev> to=<next>`.

### 6.5 Expected timeline

Three workers appear as `online`. Then:

| Event | When | Expected |
|---|---|---|
| first sight | immediately after each first heartbeat | `pending` → `online` |
| stop heartbeats | at t₀ | status keeps reading `online` (status is computed on read, `StaleAfter = 15s`) |
| first transition | t₀ + ~15 s, **up to 5 s later** because the sweeper only runs every 5 s | `online` → `stale` |
| second transition | t₀ + ~45 s (±5 s) | `stale` → `offline` |

So: **online → stale ≈ 15 s → offline ≈ 45 s**, each observed late by up to
one 5-second sweep.

### 6.6 Ctrl+C lab-b scenario

```bash
# Option 1: Ctrl+C in lab-b's terminal
# Option 2 (background process):
pkill -INT -f '/tmp/tc-b'      # matches lab-b's -data-dir on its command line
```

Then record its identity and watch it decay:

```bash
cat /tmp/tc-b/identity.json        # {"worker_id":"wrk_…","secret":"…"}
ls -l /tmp/tc-b/identity.json      # -rw-------  (mode 0600)
```

Expected over the next minute: `lab-b` stays `online` for up to 15 s after its
last heartbeat, turns `stale`, then `offline` at ~45 s. `lab-a` and `lab-c`
stay `online` the whole time (their loops are untouched — a good check that
one agent's shutdown doesn't disturb the others).

### 6.7 Restart lab-b with the SAME data dir

```bash
./bin/agent -listen 127.0.0.1:8082 -name lab-b \
  -coordinator http://127.0.0.1:9090 -token dev-token \
  -data-dir /tmp/tc-b
```

Expected:

* `LoadIdentity` finds `/tmp/tc-b/identity.json` → **the same
  `worker_id` as before** (compare the two `cat` outputs — identical).
* No second registration: `POST /v1/workers/register` is called **only** on
  first run or after a forgotten identity.
* The sweeper logs `offline` → `online` (or `stale` → `online`) within 5 s.

**Control experiment:** delete the identity to prove the re-register path:

```bash
rm /tmp/tc-b/identity.json
# restart lab-b → a NEW wrk_ id appears
```

**Optional:** restart lab-b with a *different* `-data-dir` (e.g. `/tmp/tc-b2`)
→ also a new worker ID. That is the "clear my identity" flow.

### 6.8 Clean shutdown check

Ctrl+C each agent. Each should log its shutdown line and exit promptly
(≤ 5 s; normally ≪ 1 s) with status 0 — no hang, no goroutine cut off
mid-request.

### 6.9 Regression after wiring

```bash
go vet ./...
go test -race -count=1 ./...
```

---

## 7. Common mistakes

| Mistake | Symptom | Fix |
|---|---|---|
| **Shared `-data-dir` for 2+ agents** | one `identity.json` rewritten by two processes; both heartbeat as one worker ID; `SaveIdentity` temp+rename races | one dir per agent: `/tmp/tc-a`, `/tmp/tc-b`, `/tmp/tc-c` |
| **Forgetting to wait for `Run`** | main returns while a heartbeat is in flight; deferred cleanups skipped; "why did my last heartbeat vanish?" | cancel, then `wg.Wait()` (or drain a done channel) |
| **`context.Background()` for `Run` instead of the root ctx** | `Run` never sees the signal → `wg.Wait()` blocks forever → shutdown hangs, only a second Ctrl+C saves you | pass the ctx from `signal.NotifyContext` |
| **Port clashes** (two agents on 8081, or agent/coordinator both on 9090) | `bind: address already in use` | 8081 / 8082 / 8083 for agents, 9090 for the coordinator; check with `lsof -nP -iTCP:8081 -sTCP:LISTEN` |
| **Forgetting `flag.Parse()`** | every flag silently ignored, defaults always used — *already a live bug in `main.go`* | call it immediately after registering flags |
| **`os.Exit(0)` on a failure path** | scripts/cron report success while the process died (port clash looks like a clean exit) | non-zero status on error |
| **`os.Exit` inside `Run`** | skips every `defer`, kills the local server, makes `TestClient*` kill the test binary | `Run` returns; `main` decides the exit code |
| **Calling `stop()` only via `defer`** | second Ctrl+C is swallowed while shutdown hangs | call `stop()` eagerly after the first signal (keep the defer too) |
| **Starting `Run` before the root ctx exists** | the goroutine can be handed a cancelled or non-existent context | order: ctx → client → `go Run` |
| **Skipping `specs.Collect()` error handling** | `RAMTotalBytes == 0` → coordinator returns 400 → agent logs `agent payload bug` forever | fail fast at startup with a clear message |
| **Restarting the coordinator mid-test** | in-memory registry forgets the worker → 404 → agent deletes identity and re-registers with a **new** ID, breaking the "same ID after restart" check | keep the coordinator up for the whole run |
| **`-name` applied to `Run` but not `/specs`** (or vice versa) | coordinator says `lab-b` while local `/specs` says a different hostname | apply the override in both places |

---

## 8. Self-check questions (answers at the very end)

1. Why must `client.Run` receive the root context from
   `signal.NotifyContext`, and what exact failure do you get if you pass
   `context.Background()` instead?
2. Why is `Run` launched with `go` and then waited on with a `WaitGroup`
   (or done channel) — what does each half protect against?
3. Explain the precedence between `-token`, `TC_TOKEN`, and the flag default.
   Why does setting the default *to* the env value give you that for free?
4. The doc recommends **running standalone** instead of failing fast when
   `-coordinator` is empty. State the trade-off in one sentence and say what
   operational signal makes the "silent misconfiguration" risk acceptable.
5. On the `online → stale → offline` timeline: why do we say "≈15 s" and
   "≈45 s" instead of exact times, and why does restarting lab-b with the
   same `-data-dir` preserve the worker ID?

## 9. Done checklist

- [ ] `flag.Parse()` is called after registering flags
- [ ] `-coordinator` reads `TC_COORDINATOR` as its default
- [ ] `-token` reads `TC_TOKEN` as its default
- [ ] `-data-dir` defaults to `os.UserConfigDir()/team-compute-agent`, with a
      clear non-zero exit if the config dir cannot be determined
- [ ] Empty `-coordinator` → loud `WARN`, local server still starts, `Run` not
      started (standalone mode)
- [ ] `specs.Collect()` error → clear message + non-zero exit; `-name`
      override applied to both the `Run` snapshot and the `/specs` closure
- [ ] `NewClient(coordinator, dataDir, logger)` + `go client.Run(rootCtx,
      token, specs)` on the **root** ctx, only when standalone mode is off
- [ ] WaitGroup (or done channel) added before the goroutine, released in a
      `defer`, and **waited on after cancelling**
- [ ] Root ctx from `signal.NotifyContext` covering `os.Interrupt` **and**
      `syscall.SIGTERM`; `defer stop()` kept and `stop()` called eagerly
      after the first signal
- [ ] `srv.Shutdown` with a 5s timeout before/alongside waiting for `Run`
- [ ] No `os.Exit` anywhere inside `Run`; failure paths use non-zero status
- [ ] `go vet ./...` clean; `go test -race ./...` all packages `ok`
- [ ] Manual plan: 3 agents on 8081-8083, 3 data dirs, watch shows 3 workers
- [ ] Ctrl+C lab-b → `online` → `stale` ≈15 s → `offline` ≈45 s
- [ ] Restart lab-b with the same `-data-dir` → **same `worker_id`**
- [ ] Agents exit promptly (≤5 s) with status 0 on SIGINT

---

## Answers (end of file)

**1.** `Run` is an infinite loop whose only exit is `ctx.Done()`. The root ctx
is the single thing the signal cancels, so it must be the ctx `Run` blocks on —
otherwise cancelling stops only `main`, `Run` keeps heartbeating, and the
`WaitGroup.Wait()` that is supposed to make shutdown clean blocks forever
(you'd hang until a second Ctrl+C force-kills, which then cuts a goroutine off
mid-request — precisely what waiting was meant to prevent).

**2.** `go` prevents `Run`'s forever-loop from freezing `main` (so the local
server and the wait/shutdown sequence still work). Waiting prevents `main`
from returning while that goroutine is still alive — i.e. prevents a live
goroutine being killed mid-heartbeat. Start/counter gives you "launched",
wait gives you "finished"; shutdown needs both.

**3.** Precedence: explicit flag > env var > default. `flag.String(name,
os.Getenv("TC_TOKEN"), …)` makes the env value the *default*, and
`flag.Parse` only overwrites that default when the flag actually appears on
the command line. So a flag beats the env var, the env var beats `""`, and no
code for precedence is written by hand.

**4.** Trade-off: a typo'd URL now yields a running agent that never registers
(bad) versus crashing and losing the useful local `/specs`+`/health` server
(also bad); we accept it because the agent still does useful standalone work
**and** a loud per-start `WARN` naming the flag/env var plus an empty
coordinator worker list give us an immediate, unmissable signal.

**5.** The sweeper runs every 5 s and only logs when it *notices* a change,
while `StatusFor` is computed on read against `StaleAfter=15s` /
`OfflineAfter=45s` — so the transition is detected at the first sweep at or
after t₀+15 s (and t₀+45 s): up to 5 s late, never early. The worker ID
survives the restart because the registry is keyed by what
`LoadIdentity(dir)` reads, and the same `-data-dir` returns the same
`identity.json`; the agent skips registration entirely and reuses
`wrk_…`. (If the coordinator had restarted, its in-memory registry would 404
and the agent would re-register under a new ID.)
