# Task 030 — Full acceptance test, Phases 0–4

## 1. Task overview

- **Task ID:** `task-030`
- **Project step:** Acceptance test of Phases 0 to 4. No new feature was built.
- **Problem being solved:** Verify the platform end to end with real processes, a throwaway Postgres database, three agents, real HTTP/curl calls, and targeted failure experiments.
- **Goal:** Run every requested check, paste real output, mark PASS / FAIL / NOT RUN, and list failures with proposed fixes without applying them.
- **Dependencies:** Phases 0–4 already merged on `main` at `4c271b7`.

## 2. Architecture and workflow

```mermaid
flowchart TD
    A[Static checks] --> B[Throwaway Postgres 55433]
    B --> C[Coordinator + 3 agents]
    C --> D[Fleet checks 2a-2g]
    C --> E[Model/chat checks 3a-3i]
    E --> F[Failure experiments 4j-4o]
    F --> G[Privacy checks 5p-5s]
    G --> H[Cleanup + report]
```

## 3. Files changed

Only this report document was added. No product code was changed. Temporary fake-worker sources, binaries, logs and data directories were deleted; the throwaway container `tc-pg-accept` was removed.

## 4. Functions and methods explained

No new functions were written. The checks exercised these existing paths:

- `coordinator.NewHandlerWithGateway` and its route table.
- `Server.handleHeartbeat`, `handleRegister`, `handleCreateJoinToken`, `handleAddModel`, `handleDownloadModel`, `handleLoadModelOnWorker`, `handleChat`, `handleConnect`.
- `Gateway.Send`, `TaskStreams`, `RunReaper`.
- Agent `Client.Run`, `RunCommands`, `CommandHandler.Handle`, `runTask`.
- Web `readSSE`.

## 5. Algorithms and logic

This task used procedural verification: start real processes, make real HTTP calls, inspect real logs and database rows. No new algorithm was introduced. Repeated tests used `-race -count=3` and `-count=10` to expose flakiness.

## 6. Engineering decisions

| Decision | Why | Alternative | Trade-off |
|---|---|---|---|
| Throwaway Postgres on 55433 | 55432 is held by `tc-pg-112`, which must not be touched. | Stop existing container. | Used a different port as authorized. |
| Fake workers for Sections 3–4 | `brew install llama.cpp` failed; real model checks become NOT RUN. | Skip Sections 3–4. | Real-model behaviour is unverified. |
| Separate `/tmp/tc-a`, `/tmp/tc-b`, `/tmp/tc-c` | Agent identity is per data dir; required by the rules. | Shared dir. | More setup cleanup. |
| No fixes applied | Explicit instruction: propose only. | Patch failures immediately. | Known failures remain until approved. |

## 7. Go concepts and patterns learned

- Foreign keys restrict `TRUNCATE` unless dependent tables are included or `CASCADE` is used (Section 1 failure).
- Status is derived from `LastSeen`; restored workers can look online before their first new heartbeat (Section 2e failure).
- `http.Flusher` and SSE framing confirmed with timestamped `curl -N` lines.
- Client disconnect is observed through `r.Context().Done()` and marks the task cancelled.
- A worker WebSocket disconnect fails its running tasks immediately and ends the SSE stream with `worker_lost`.

## 8. Testing explained — real output

### Section 1: static and automated

```text
$ git status --short
$ git log --oneline -15
4c271b7 Merge follow-up: no content leaks and SSE parser tests
2beab96 docs: explain the leak audit and SSE parser tests
580dab0 web: add vitest and test SSE chunk boundaries
d1b86a9 test: prove prompts and answers stay out of logs
965d044 coordinator: classify worker errors before logging them
0a43acb Merge fix: retry test timing
c1feeb4 test: wait for the retried task result before asserting it
cf0827b docs: record the fake-worker manual checks for steps 4.4 and 4.5
c9dc713 Merge step 4.6: chat page
a7ce568 docs: explain the step 4.6 chat page
e30c44e web: link the chat page from the dashboard
74e8fa1 web: add chat page with streaming answers and stop control
56bed3e web: parse SSE frames for streaming chat answers
7913c3f Merge fix: step 4.5 test timing
7d83468 test: wait for the failed task after the SSE error frame
```

```text
$ go vet ./...
VET_EXIT=0
$ go test -race -count=3 ./...
ok  	node-agent/cmd/agent	2.554s
?   	node-agent/cmd/coordinator	[no test files]
ok  	node-agent/internal/agent	8.583s
ok  	node-agent/internal/agent/runtime	9.348s
ok  	node-agent/internal/api	3.362s
ok  	node-agent/internal/coordinator	23.521s
ok  	node-agent/internal/coordinator/registry	4.872s
ok  	node-agent/internal/coordinator/scheduler	2.393s
ok  	node-agent/internal/coordinator/store	2.203s
ok  	node-agent/internal/metrics	2.710s
ok  	node-agent/internal/server	2.885s
?   	node-agent/internal/specs	[no test files]
?   	node-agent/migrations	[no test files]
TEST_EXIT=0
```

```text
$ TC_TEST_DB=postgres://postgres:dev@127.0.0.1:55433/tc_accept_test?sslmode=disable go test -race -count=1 ./internal/coordinator/store -v
=== RUN   TestPostgresSaveLoadAndTouchLastSeen
2026/12/04 18:02:10 OK   001_init.sql (78.26ms)
2026/12/04 18:02:10 OK   002_drop_worker_status.sql (16.98ms)
2026/12/04 18:02:10 OK   003_models.sql (17.18ms)
2026/12/04 18:02:10 OK   004_tasks.sql (27.91ms)
2026/12/04 18:02:10 goose: successfully migrated database to version: 4
    postgres_test.go:51: truncate: ERROR: cannot truncate a table referenced in a foreign key constraint (SQLSTATE 0A000)
--- FAIL: TestPostgresSaveLoadAndTouchLastSeen (0.29s)
=== RUN   TestPostgresTokenConsumeRules
2026/12/04 18:02:10 goose: no migrations to run. current version: 4
    postgres_test.go:142: truncate: ERROR: cannot truncate a table referenced in a foreign key constraint (SQLSTATE 0A000)
--- FAIL: TestPostgresTokenConsumeRules (0.06s)
=== RUN   TestPostgresConcurrentConsumeHonorsMaxUses
2026/12/04 18:02:10 goose: no migrations to run. current version: 4
    postgres_test.go:179: truncate: ERROR: cannot truncate a table referenced in a foreign key constraint (SQLSTATE 0A000)
--- FAIL: TestPostgresConcurrentConsumeHonorsMaxUses (0.05s)
=== RUN   TestPostgresStoresNoPlainSecrets
2026/12/04 18:02:10 goose: no migrations to run. current version: 4
    postgres_test.go:215: truncate: ERROR: cannot truncate a table referenced in a foreign key constraint (SQLSTATE 0A000)
--- FAIL: TestPostgresStoresNoPlainSecrets (0.05s)
=== RUN   TestPostgresModels
2026/12/04 18:02:11 goose: no migrations to run. current version: 4
    postgres_test.go:259: truncate: ERROR: cannot truncate a table referenced in a foreign key constraint (SQLSTATE 0A000)
--- FAIL: TestPostgresModels (0.05s)
=== RUN   TestCanTransition
--- PASS: TestCanTransition (0.00s)
=== RUN   TestMemoryTaskStoreConflict
--- PASS: TestMemoryTaskStoreConflict (0.00s)
FAIL
FAIL	node-agent/internal/coordinator/store	1.491s
FAIL
TEST_EXIT=1
```

```text
$ sed -n 1,70p internal/coordinator/store/postgres_test.go   (relevant line)
if _, err := pool.Exec(ctx, "TRUNCATE workers, join_tokens, models RESTART IDENTITY"); err != nil {
    t.Fatalf("truncate: %v", err)
}
$ grep -n REFERENCES migrations/*.sql
migrations/004_tasks.sql:7:    worker_id TEXT REFERENCES workers(id),
```

```text
$ cd web && npm run build
▲ Next.js 16.4.6 (Turbopack)
- Cache Components enabled
- Partial Prefetching enabled
✓ Compiled successfully in 668ms
  Running TypeScript ...
  Finished TypeScript in 3.2s ...
✓ Generating static pages using 3 workers (6/6) in 433ms

Route (app)
┌ ○ /
├ ○ /_not-found
├ ○ /chat
└ ○ /login

BUILD_EXIT=0
$ npm run lint
> web@0.1.0 lint
> eslint
LINT_EXIT=0
```

```text
$ go test -race -count=10 -run '^TestThreeAgentHeartbeatIntegration$' ./internal/coordinator
ok  	node-agent/internal/coordinator	11.893s
INTEGRATION_EXIT=0
$ go test -race -count=10 -run '^(TestChat|TestStreamEventRouting)' ./internal/coordinator
ok  	node-agent/internal/coordinator	6.855s
CHAT_REAPER_EXIT=0
```

### Section 2: fleet, real processes

```text
=== 2a: auth ===
-- no cookie --
HTTP 401
-- wrong password --
HTTP 401
-- right password headers --
HTTP/1.1 200 OK
Set-Cookie: tc_session=...; Path=/; Expires=Sat, 05 Dec 2026 03:03:43 GMT; Max-Age=43200; HttpOnly; SameSite=Lax
-- authorized workers --
HTTP 200

=== 2b (rerun without `timeout`, which is unavailable on macOS) ===
time=... level=WARN msg="register failed" err="register: unexpected status 401"
time=... level=WARN msg="register failed" err="register: unexpected status 401"
time=... level=WARN msg="register failed" err="register: unexpected status 401"
worker_count=1

=== 2c: numbers change ===
-- curl 1 --
count=3
  id=... status=pending cpu=0.0 ram=0
-- curl 2 --
count=3
  id=... status=online cpu=40.0 ram=2205798400
  id=... status=online cpu=39.9 ram=2206191616
  id=... status=online cpu=39.9 ram=2206191616

=== 2d: stale/offline/restart with same data dir ===
-- after 16s --
  one worker: status=stale
-- after another 30s --
  same worker: status=offline
-- restarted with same data dir --
  same three worker IDs, count=3

=== 2e: coordinator restart ===
-- right after restart --
  two workers: status=online cpu=0.0 ram=0
  one worker: status=offline cpu=0.0 ram=0
-- 6s after restart --
  all three: status=online with fresh CPU/RAM
time=... msg="loaded persisted workers" count=3

=== 2f ===
Table "public.workers" columns: id, hostname, os, arch, cpu_model, cpu_cores,
ram_total_bytes, labels, secret_hash (bytea), last_seen_at, agent_version, created_at
SELECT count(*) ... plain-secret-like rows: 0
no token, password or Bearer value in logs

=== 2g (rerun with correct process handling) ===
agent_exit_code=0 elapsed_ms=38
busy_port_exit=1
level=ERROR msg="http server failed" err="listen tcp 127.0.0.1:8191: bind: address already in use"
```

### Section 3: models and chat (fake workers)

```text
$ which llama-server
llama-server not found
$ find . ~/models -name '*.gguf'
/Users/admin/models/qwen2.5-1.5b-instruct-q4_k_m.gguf
```

`brew install llama.cpp` failed; see §10 failures.

```text
=== 3a ===
invalid model: file must not contain path separators
HTTP 400
=== 3b ===
HTTP/1.1 200 OK
Accept-Ranges: bytes
Content-Length: 1000
Content-Type: text/plain; charset=utf-8
Range bytes=0-99 -> 100
no auth -> HTTP 401
=== 3c ===
=== RUN   TestDownloadResumesFromHalf
--- PASS: TestDownloadResumesFromHalf (0.02s)
=== RUN   TestVerifySHA256RemovesCorruptFile
--- PASS: TestVerifySHA256RemovesCorruptFile (0.00s)
=== RUN   TestEnsureReplacesCorruptFile
--- PASS: TestEnsureReplacesCorruptFile (0.00s)
PASS
=== 3d (fake workers) ===
HTTP 202 for both workers; model_state=ready for both
pgrep llama-server: none
=== 3e ===
18:07:36.152 data: {"worker":"fake-a"}
18:07:36.195 data: {"choices":[{"delta":{"content":"tok00 "}}]}
18:07:36.398 data: {"choices":[{"delta":{"content":"tok01 "}}]}
...
18:07:38.653 data: {"choices":[{"delta":{"content":"tok10 "}}]}
=== 3f final rerun ===
task status: tsk_f8b4d1984fb8|cancelled
=== 3g rerun (model registered, no workers) ===
{"error":"no capacity"}
HTTP 503
=== 3h ===
level=INFO msg="scheduling decision" task=tsk_2cbc614b47be worker=wrk_... worker_name=fake-a score=88 candidates=2
```

### Section 4: failure experiments (fake workers)

```text
=== 4j ===
data: {"worker":"j-a"}
data: {"choices":[{"delta":{"content":"mid0 "}}]}
data: {"choices":[{"delta":{"content":"mid1 "}}]}
data: {"choices":[{"delta":{"content":"mid2 "}}]}
event: error
data: {"error":"worker_lost"}
level=WARN msg="task failed" ... reason=worker_lost
pgrep after kill -9: none
other worker still online: ['online', 'online', 'online']

=== 4k ===
data: {"worker":"k-a"}
data: {"worker":"k-b"}
data: {"choices":[{"delta":{"content":"tok00 "}}]}
level=INFO msg="retrying task on another worker" ... score=70 candidates=5
pgrep after kill -9: none

=== 4l (simulated llama-server failure) ===
data: {"worker":"l-a"}
data: {"worker":"l-b"}
data: {"choices":[{"delta":{"content":"tok00 "}}]}
level=INFO msg="retrying task on another worker" ... score=70 candidates=7

=== 4m ===
covered by Section 2e: agents reconnected, heartbeats continued, same 3 IDs

=== 4n / 4o ===
pgrep -fl llama-server: none
```

### Section 5: privacy and security

```text
=== 5p ===
marker absent from coordinator/agent logs
database columns named 'messages': 0
=== 5q ===
Table "public.tasks": id, user_id, model, status, worker_id, created_at,
started_at, finished_at, error, prompt_tokens, completion_tokens
=== 5r ===
grep -RIn 'os/exec' --include='*.go' internal cmd | grep -v '_test.go'
internal/agent/runtime/supervisor.go:11:	"os/exec"
=== 5s ===
122: POST /v1/workers/{id}/heartbeat   requireWorker
123: GET  /v1/workers/{id}/connect     requireWorker
124: POST /v1/workers/register         open (join token in body)
127: POST /v1/workers/{id}/models      requireAdmin
128: POST /v1/admin/login              open (password in body)
130: GET  /v1/workers                  requireAdmin
131: POST /v1/join-tokens              requireAdmin
133: POST /v1/chat/completions         requireAdmin
136: POST /v1/models                   requireAdmin
137: GET  /v1/models                   requireAdminOrWorker
138: GET  /v1/models/{name}/download   requireWorkerSecret
```

## 9. Execution walkthrough

1. Static checks ran against the clean `main` tree at `4c271b7`.
2. A throwaway Postgres 16 container (`tc-pg-accept`) was created on 55433; `tc-pg-112` and `tc-pg` were left running untouched.
3. The coordinator and three agents ran as real binaries with separate data dirs.
4. Fleet auth, token exhaustion, liveness transitions, persistence, shutdown and port-conflict checks were executed with curl/psql.
5. `brew install llama.cpp` failed, so model/chat/failure checks used temporary fake WebSocket workers and are marked accordingly.
6. Privacy checks grepped logs and the database for `BANANA77`, inspected `\d tasks`, grepped `os/exec`, and listed every route with its auth wrapper.
7. All test processes were killed and the throwaway container removed.

## 10. Failures (not fixed, as instructed)

### FAIL 1 — Postgres store tests cannot truncate

```text
postgres_test.go:51: truncate: ERROR: cannot truncate a table referenced in a foreign key constraint (SQLSTATE 0A000)
--- FAIL: TestPostgresSaveLoadAndTouchLastSeen (0.29s)
... same error at lines 142, 179, 215, 259 ...
FAIL	node-agent/internal/coordinator/store	1.491s
```

Proposed fix: change `internal/coordinator/store/postgres_test.go` to
`TRUNCATE workers, join_tokens, models, tasks RESTART IDENTITY` (or add
`CASCADE`), matching the new `tasks_worker_id_fkey` introduced by
`migrations/004_tasks.sql`. Not applied.

### FAIL 2 — `brew install llama.cpp` failed

```text
Warning: A newer Command Line Tools release is available.
==> Installing llama.cpp dependency: sphinx-doc (9.2.0)
Last 15 lines from .../sphinx-doc/02.python3.15.log:
python3.15 -m pip --python=/usr/local/Cellar/sphinx-doc/9.2.0/libexec/bin/python install ...
/usr/local/opt/python@3.15/bin/python3.15: No module named pip.__main__; 'pip' is a package and cannot be directly executed
BREW_EXIT=1
llama-server not found
zsh:1: command not found: llama-server
```

Proposed fix: install a prebuilt `llama-server` binary from the upstream release assets instead of building the Homebrew formula (which drags in sphinx-doc/rust/node and fails on this macOS 13 Tier-3 setup). Needs your approval before any download/install. Not applied.

### FAIL 3 — restored workers looked online immediately after coordinator restart

```text
-- right after restart --
  two workers: status=online cpu=0.0 ram=0
  one worker: status=offline cpu=0.0 ram=0
```

Expected by the acceptance criteria: offline at first, online ~5s later.
Proposed fix: when loading persisted workers in `cmd/coordinator/main.go`,
clear `LastSeen` (or mark them pending) until a fresh heartbeat arrives.
Not applied.

## 11. Important lessons

- Acceptance tests find issues that unit tests hide: a new foreign key broke old test cleanup, and status derivation made restored workers look online too early.
- A test harness must not itself cancel the stream (`head -12` did); that produced a misleading failure until rerun.
- macOS lacks GNU `timeout` and `date +%s%N`; the harness needed different process/timing handling.
- Real-model checks are meaningless without a real binary; they must be explicitly NOT RUN, not inferred from fake-worker success.

## 12. Future considerations and hand work

- **Necessary now (your decision):** approve fixes 1–3, then install a prebuilt `llama-server` if you want real-model checks.
- **Left to you by hand:** browser clicks on the worker dashboard (Load model dropdown/button) and `/chat` (send, Stop, Retry); real-model load/inference and benchmark numbers.
- **Unnecessary at this stage:** Phase 5 work.
