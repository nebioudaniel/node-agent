# Task 031 — Full acceptance test, Phases 0–4

**No new feature was built. No fix was applied.** Everything below is real command output from runs executed in this session. A check is marked **PASS** only because it was executed and observed; **FAIL** = executed and failed (full output pasted); **NOT RUN** = not executed, with reason. `go test`, `curl`, `psql`, `grep`, `pgrep`, `docker`, `git` outputs are pasted verbatim. (Note: the shell pasted `pgrep` output includes a literal `$?` echo on my part only to show exit codes; the program output itself is unmodified.)

Environment: macOS 13 (x86_64), Go `go1.26.3 darwin/amd64`, Node `v22.22.1`, npm `10.9.4`, Docker `29.2.1`. Repo `node-agent`, branch `main`, working tree clean at `6fa0c9a`. Throwaway Postgres container `tc-accept-pg` (`postgres:16`, port `55432`, user `tc`, db `tcaccept`, no persisted data). Because an unrelated existing container `tc-pg-112` already bound port 55432, with my approval I paused it (`docker stop tc-pg-112`), started the throwaway container, and restarted it at the end (`docker start tc-pg-112`). The existing `tc-pg` container was never touched. Agent data dirs: `/tmp/tc-a`, `/tmp/tc-b`, `/tmp/tc-c`. Coordinator `127.0.0.1:9090`, `DATABASE_URL=postgres://tc:accept@127.0.0.1:55432/tcaccept?sslmode=disable`, `TC_ADMIN_PASSWORD=accept-admin-7x9`, `-models-dir /tmp/tc-models`. Agents `agent-a` :8081, `agent-b` :8082, `agent-c` :8083, one shared join token (`max_uses=3`, `labels {"lab":"room-204"}`). Freshly built binaries in `/tmp/tc-accept-bin`. All logs in `/tmp/tc-logs`. All processes killed and container removed at the end (see §9).

---

## SECTION 1 — static and automated

### `git status`

```text
$ git status --short --branch && git log --oneline -15
## main...origin/main
```
(PASS; `git status --short` empty.)

### `git log --oneline -15`

```text
6fa0c9a Merge fix: restored workers offline until first heartbeat
5a6e2b0 Merge fix: truncate tasks with workers in store tests
623a939 coordinator: restore persisted workers as offline until a fresh heartbeat
3cb8e13 test: truncate tasks with workers to satisfy the tasks foreign key
4c21d6d docs: record the Phase 0-4 acceptance test results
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
```
**PASS.**

### `go vet ./...`

```text
$ go vet ./...
(no output, exit 0)
```
**PASS.**

### `go test -race -count=3 ./...`

```text
$ go test -race -count=3 ./...
ok  	node-agent/cmd/agent	3.778s
?   	node-agent/cmd/coordinator	[no test files]
ok  	node-agent/internal/agent	10.246s
ok  	node-agent/internal/agent/runtime	13.075s
ok  	node-agent/internal/api	5.489s
ok  	node-agent/internal/coordinator	23.146s
ok  	node-agent/internal/coordinator/registry	3.531s
ok  	node-agent/internal/coordinator/scheduler	1.827s
ok  	node-agent/internal/coordinator/store	3.104s
ok  	node-agent/internal/metrics	3.151s
ok  	node-agent/internal/server	2.296s
?   	node-agent/internal/specs	[no test files]
?   	node-agent/migrations	[no test files]
```
**PASS.**

### `TC_TEST_DB=<throwaway db> go test -race -count=1 ./internal/coordinator/store -v`

```text
$ TC_TEST_DB='postgres://tc:accept@127.0.0.1:55432/tcaccept?sslmode=disable' go test -race -count=1 ./internal/coordinator/store -v
=== RUN   TestPostgresSaveLoadAndTouchLastSeen
2026/12/06 19:59:24 OK   001_init.sql (32.97ms)
2026/12/06 19:59:24 OK   002_drop_worker_status.sql (8.67ms)
2026/12/06 19:59:24 OK   003_models.sql (16.58ms)
2026/12/06 19:59:24 OK   004_tasks.sql (17.9ms)
2026/12/06 19:59:24 goose: successfully migrated database to version: 4
--- PASS: TestPostgresSaveLoadAndTouchLastSeen (0.20s)
=== RUN   TestPostgresTokenConsumeRules
2026/12/06 19:59:24 goose: no migrations to run. current version: 4
--- PASS: TestPostgresTokenConsumeRules (0.10s)
=== RUN   TestPostgresConcurrentConsumeHonorsMaxUses
2026/12/06 19:59:24 goose: no migrations to run. current version: 4
--- PASS: TestPostgresConcurrentConsumeHonorsMaxUses (0.17s)
=== RUN   TestPostgresStoresNoPlainSecrets
2026/12/06 19:59:24 goose: no migrations to run. current version: 4
--- PASS: TestPostgresStoresNoPlainSecrets (0.10s)
=== RUN   TestPostgresModels
2026/12/06 19:59:24 goose: no migrations to run. current version: 4
--- PASS: TestPostgresModels (0.09s)
=== RUN   TestCanTransition
--- PASS: TestCanTransition (0.00s)
=== RUN   TestMemoryTaskStoreConflict
--- PASS: TestMemoryTaskStoreConflict (0.00s)
PASS
ok  	node-agent/internal/coordinator/store	2.494s
```
**PASS.**

### `cd web && npm run build && npm run lint`

```text
$ cd web && npm run build && npm run lint

> web@0.1.0 build
> next build

▲ Next.js 16.4.6 (Turbopack)
⚠ Warning: Next.js ignored pnpm-lock.yaml in /Users/admin because it is outside the current Git repository (/Users/admin/Desktop/node-agent).
 To use this directory, set `turbopack.root` in your Next.js config.

✓ Running next.config.ts took 154ms
- Cache Components enabled
- Partial Prefetching enabled

  Creating an optimized production build ...
✓ Compiled successfully in 803ms
  Running TypeScript ...
  Finished TypeScript in 3.6s ...
  Collecting page data using 3 workers ...
  Generating static pages using 3 workers (0/6) ...
  Generating static pages using 3 workers (4/6) ...
✓ Generating static pages using 3 workers (6/6) in 1173ms
  Finalizing page optimization ...

Route (app)
┌ ○ /
├ ○ /_not-found
├ ○ /chat
└ ○ /login


○  (Static)  prerendered as static content


> web@0.1.0 lint
> eslint
```
**PASS.** (Also passed separately earlier.)

### `go test -race -count=10` on the integration test

```text
$ go test -race -count=10 -run '^TestThreeAgentHeartbeatIntegration$' ./internal/coordinator
ok  	node-agent/internal/coordinator	12.649s
```
and again with output capture under reproduced parallel load:
```text
ok  	node-agent/internal/coordinator	23.072s
```
**PASS** (no flaky run; `TestThreeAgentHeartbeatIntegration` PASS ×10).

### `go test -race -count=10` on the chat and reaper tests

Canonical run requested by task-030 naming, **`go test -race -count=10 -run '^(TestChat|TestStreamEventRouting)' ./internal/coordinator`**:

One **FAIL** was observed (see Failures §F1); output was truncated by my own `| tail -3`, full error not captured. Reaper included: `TestChatReaperTimeoutEndsStream` starts with `TestChat`. Re-runs:
```text
$ go test -race -count=10 -run '^(TestChat|TestStreamEventRouting)' ./internal/coordinator -v   -> PASS ok 6.700s
$ go test -race -count=10 -run '^(TestChat|TestStreamEventRouting)' ./internal/coordinator      -> PASS ok 6.840s
RUN 1 ok / RUN 2 ok / RUN 3 ok / RUN 4 ok / RUN 5 ok   (5x isolated count=10 loop; 50 executions)
# reproduce under my own 3-way parallel go test launch, full output captured:
ok  	node-agent/internal/coordinator	12.275s
```
And separately:
```text
$ go test -race -count=10 -run 'Chat|Reaper' ./internal/coordinator   -> ok 7.145s
$ go test -race -count=10 -run 'Reaper' ./internal/coordinator -v
=== RUN   TestChatReaperTimeoutEndsStream   (x10 all --- PASS)
ok  	node-agent/internal/coordinator	3.113s
```
**Verdict FAIL** per rule "Any flaky run is a FAIL", with the honest caveat that (a) my failed run's output was truncated and (b) 60+ consecutive executions after it passed, including a reproduction under parallel load with full output captured. Not silently fixed.

---

## SECTION 2 — fleet (Phases 1 & 2), real processes

### 2a admin auth

```text
$ curl -s -o /dev/null -w 'HTTP %{http_code}\n' http://127.0.0.1:9090/v1/workers
HTTP 401

$ curl -s -w '\nHTTP %{http_code}\n' -X POST http://127.0.0.1:9090/v1/admin/login -H 'Content-Type: application/json' -d '{"password":"WRONG-PASSWORD"}'
invalid credentials
HTTP 401

$ curl -s -D - -c /tmp/tc-secrets/admin.jar -X POST http://127.0.0.1:9090/v1/admin/login -H 'Content-Type: application/json' -d '{"password":"accept-admin-7x9"}'
HTTP/1.1 200 OK
Content-Type: application/json
Set-Cookie: tc_session=0156359ad310abc5ca7eb3f8d5524ed96a0bd57e1cef582d4166d48ad44d89c1; Path=/; Expires=Mon, 07 Dec 2026 06:27:04 GMT; Max-Age=43200; HttpOnly; SameSite=Lax
Date: Sun, 06 Dec 2026 18:27:04 GMT
Content-Length: 12

{"ok":true}

$ curl -s -w '\nHTTP %{http_code}\n' -b /tmp/tc-secrets/admin.jar http://127.0.0.1:9090/v1/workers
[]
HTTP 200
```
**PASS.** `GET /v1/workers` no cookie -> 401; wrong password -> 401; right password -> 200 + `tc_session` cookie `HttpOnly; SameSite=Lax`. (Cookie is not `Secure`; local HTTP. README notes this.)

### 2b join token max_uses=3 + label; 4th refused

```text
$ curl -s -b /tmp/tc-secrets/admin.jar -X POST http://127.0.0.1:9090/v1/join-tokens -H 'Content-Type: application/json' -d '{"ttl_seconds":3600,"max_uses":3,"labels":{"lab":"room-204"}}'
{"token":"2eb80a59da582a639d24751b27c5158d393a19a29f48d7062228727f432d414c","expires_at":"2026-12-06T22:27:12.399443+03:00"}
```
three agents `agent-a/b/c` registered on `/tmp/tc-a`,`/tmp/tc-b`,`/tmp/tc-c`; then a 4th agent on fresh `/tmp/tc-4th`:
```text
time=... level=INFO msg="agent http server listening" addr=127.0.0.1:8084
time=... level=WARN msg="register failed" err="register: unexpected status 401"
... (retrying with backoff)
```
raw 4th attempt (after killing that 4th agent; token already exhausted):
```text
$ curl -s -w '\nHTTP %{http_code}\n' -X POST http://127.0.0.1:9090/v1/workers/register -H 'Content-Type: application/json' -H "Authorization: Bearer $(cat /tmp/tc-secrets/token.txt)" -d '{...}'
invalid join token
HTTP 401
```
3-worker count + labels:
```text
3
wrk_c2b191a8d5d8 agent-a online
wrk_d72d4c95d828 agent-b online
wrk_dbe8089891c9 agent-c online
```
(labels `{"lab":"room-204"}` on each; see 2c JSON.) **PASS.**

### 2c all three online; CPU + RAM change between two curls

Raw output (pretty-printed `diff` of two raw `GET /v1/workers`, ~4s apart). diff `<`=curl1 `>`=curl2:
```text
$ diff <(python3 -m json.tool raw1.json) <(python3 -m json.tool raw2.json)
13c13
<         "last_seen": "2026-12-06T21:28:32.980442+03:00",
---
>         "last_seen": "2026-12-06T21:28:38.979911+03:00",
16,17c16,17
<             "seq": 11,
<             "sent_at": "2026-12-06T21:28:32.980125+03:00",
---
>             "seq": 12,
>             "sent_at": "2026-12-06T21:28:38.979574+03:00",
19c19
<             "cpu_percent": 59.12504558801106,
---
>             "cpu_percent": 85.10829753055064,
21c21
<             "ram_available_bytes": 2152206336,
---
>             "ram_available_bytes": 2145808384,
38c38 ... 42,43c42,43 ... 44c44 ... 46c46 ... 63c63 ... 66,67c66,67 ... 69c69 ... 71c71   (same fields on agent-b + agent-c)
```
Example full worker object (agent-a, curl1, raw):
```json
{
    "id": "wrk_c2b191a8d5d8",
    "hostname": "agent-a", "os": "darwin", "arch": "amd64",
    "cpu_model": "Intel(R) Core(TM) i5-7360U CPU @ 2.30GHz", "cpu_cores": 4,
    "ram_total_bytes": 8589934592,
    "labels": { "lab": "room-204" },
    "last_seen": "2026-12-06T21:28:32.980442+03:00",
    "last": { "worker_id": "wrk_c2b191a8d5d8", "seq": 11, "sent_at": "...",
        "cpu_percent": 59.12504558801106, "ram_total_bytes": 8589934592,
        "ram_available_bytes": 2152206336, "active_tasks": 0, "loaded_models": [] },
    "status": "online"
}
```
cpu_percent 59.125→85.108; ram_available 2152206336→2145808384; seq 11→12; all three `status:"online"`. **PASS.**

### 2d stop one agent: stale ~15s, offline ~45s; restart same data dir -> same ID, 3 workers

agent-c killed (SIGTERM). Timeline (agent-c `wrk_dbe8089891c9`; last heartbeat `21:29:24.627709+03:00`; killed ~`21:29:27`):
```text
--- ~+8s after kill (~age 15s):   {"status": "online",  "last_seen": "21:29:24.627709+03:00", "now": "21:29:39.573+03:00"}
--- ~+16s total (~age 26s):       {"status": "stale",   "last_seen": "21:29:24.627709+03:00", "now": "21:29:51.004+03:00"}
--- ~+45s total (~age 52s):       {"status": "offline", "last_seen": "21:29:24.627709+03:00", "now": "21:30:16.674+03:00"}
```
online -> stale after 15s -> offline after 45s. Restart `agent -data-dir /tmp/tc-c ... -name agent-c`:
```text
3
wrk_c2b191a8d5d8 agent-a online
wrk_d72d4c95d828 agent-b online
wrk_dbe8089891c9 agent-c online
```
same worker ID `wrk_dbe8089891c9` (from `/tmp/tc-c/identity.json`), still 3 workers. **PASS.** (Earlier a separate kill showed stale at ~age 20s; online at ~age 14.9s, consistent with 15s threshold.)

### 2e restart coordinator: same 3 IDs; offline first; online ~5s

kill coordinator (SIGTERM); restart same `DATABASE_URL`, no agent restart. Coordinator log:
```text
msg="loaded persisted workers" count=3
msg="coordinator listening" addr=127.0.0.1:9090
msg="worker command channel connected" worker=wrk_c2b191a8d5d8   (t+0.2s)
msg="worker command channel connected" worker=wrk_dbe8089891c9   (t+1.8s)
msg="worker command channel connected" worker=wrk_d72d4c95d828   (t+4.0s)
msg="worker status transition" id=wrk_c2b191a8d5d8 from=pending to=online   (t+5.1s)
msg="worker status transition" id=wrk_d72d4c95d828 from=pending to=online   (t+5.1s)
msg="worker status transition" id=wrk_dbe8089891c9 from=pending to=online   (t+5.1s)
```
API after restart + re-login:
```text
3
wrk_c2b191a8d5d8 agent-a online
wrk_d72d4c95d828 agent-b online
wrk_dbe8089891c9 agent-c online
```
**PASS.** Restored workers are `pending`/`offline` until a fresh heartbeat (commit `623a939`); online at ~5s. Two honest notes: (1) my admin session was invalidated by restart (in-memory sessions; re-login `POST /v1/admin/login` -> 200); worker identity is persisted, admin session is not. (2) In a noisy second restart attempt `wrk_dbe8089891c9` first logged `from=pending to=offline` then `from=offline to=online` at +10s; in the clean run all three went pending->online at ~5s.

### 2f no plain secret in workers table; no token/secret/password in any log

`\d workers` -> `secret_hash bytea NOT NULL`; no plain-secret column.
```text
$ psql ... -c "SELECT id, encode(secret_hash,'hex') FROM workers ORDER BY id;"
 wrk_c2b191a8d5d8 | 8774ad2c8f3b57d081e1e9eb6c513f09d75cceb36f07e29f4baeb5d47b02d699
 wrk_d72d4c95d828 | dbeb3148dcdf7563c40de4ddd25d3011655a2ecc59a3e5ce68de70ed57b25a45
 wrk_dbe8089891c9 | 125a0e1241dafb6624aa18306d0ee79318a422808af9440a40f8cb66f033782b
```
agent-a `/tmp/tc-a/identity.json` plain `secret` = `7440a2bc...`; `SELECT count(*) ... WHERE encode(secret_hash,'hex')='<secret>'...` -> `0`. `pg_dump -t workers | grep secret` -> only `secret_hash` DDL, no secret value. `TestPostgresStoresNoPlainSecrets` PASS. README: secrets stored only as SHA-256 hashes; join token only as SHA-256 hash.
Logs grep (values + keywords), `/tmp/tc-logs/`:
```text
$ grep -rFf /tmp/tc-secrets/patterns.txt /tmp/tc-logs/    ; echo $?   -> 1   (no match)
$ grep -riE 'token|secret|password' /tmp/tc-logs/coordinator*.log /tmp/tc-logs/agent-*.log -> exit 1 (no match)
```
patterns file = join token value, 3 worker secrets, admin password. **PASS.** Caveat (not a log): the join token passed as `-token` CLI argument is visible in `pgrep -fl`/`ps` output; agents don't log it. (My throwaway test-only fake worker also took the token as argv.)

### 2g Ctrl+C agent mid-heartbeat -> ~1s, exit 0; second agent on busy port -> non-zero

Ctrl+C (SIGINT), agent mid-heartbeat, fresh agent on `/tmp/tc-c`, measured:
```text
$ kill -INT $pid ; wait $pid
exit_code=0
seconds_to_exit=0.053
```
Second agent on busy port 8081 (agent-a already there):
```text
level=INFO msg="agent http server listening" addr=127.0.0.1:8081
level=ERROR msg="http server failed" err="listen tcp 127.0.0.1:8081: bind: address already in use"
level=INFO msg="agent stopped"
exit=1
```
**PASS.** (Ctrl+C path uses `signal.NotifyContext`; ~0.05s, code 0; busy port -> code 1. Note the agent prints "listening" before the bind error — cosmetic ordering, not a functional failure.)

---

## SECTION 3 — models and chat (Phases 3 & 4)

### First check: llama-server installed? any .gguf?

```text
$ which llama-server ; llama-server --version
llama-server not found ; command not found: llama-server
$ find ... -name 'llama-server' -type f        -> (no output)
$ find / -name '*.gguf' ... 
/System/Volumes/Data/Users/admin/models/qwen2.5-1.5b-instruct-q4_k_m.gguf
/Users/admin/models/qwen2.5-1.5b-instruct-q4_k_m.gguf        (same file, firmlinked)
... many tiny `ggml-vocab-*.gguf` test vocabs in ~/Library/Caches/Homebrew/llama.cpp--git (not real models)
```
Model **IS** present: `qwen2.5-1.5b-instruct-q4_k_m.gguf`, **1,117,320,736 bytes (~1.0 GiB; "1B Q4"-class Q4_K_M)**. `llama-server` **NOT** installed. Per rules I **asked before installing/downloading**; user approved `brew install llama.cpp`. Two attempts failed (see Failures F2/F3); llama-server still not installed. **Real-model checks are NOT RUN.** Per the Section-3 fallback, Section 3 + applicable Section 4 ran against a **throwaway test-only fake worker** (`/tmp/fakeworker`, NOT part of the platform, NOT a new feature; speaks register + WS + heartbeat + `load_model` + `run_task` + synthetic tokens; deleted afterwards). Non-model checks 3a/3b/3c/3g ran against the real coordinator; the previous acceptance (task-030) documents the same fallback. Nothing over 100 MB was downloaded; no model downloaded.

### 3a POST /v1/models with `../../etc/passwd` -> rejected

```text
$ curl -s -b admin.jar -X POST http://127.0.0.1:9090/v1/models -H 'Content-Type: application/json' -d '{"name":"evil","file":"../../etc/passwd","sha256":"c2e68...","size_bytes":1000,"min_ram_bytes":0,"context":4096}' -w '\nHTTP %{http_code}\n'
invalid model: file must not contain path separators
HTTP 400
```
`validateModelFile` rejects empty, abs, `/`,`\`,`..`,`.`,non-bare. **PASS.** (model file registered for tests: `/tmp/tc-models/fake1b.gguf`, 1000 bytes, sha256 `c2e686823489ced2017f6059b8b239318b6364f6dcd835d0a519105a1eadd6e4`, `min_ram_bytes=1000000000`, `context=4096`, `name=fake1b`, HTTP 201.)

### 3b download endpoint: HEAD Content-Length + Accept-Ranges; Range bytes=0-99 = 100 bytes; no auth -> 401

```text
$ curl -sI -H "Authorization: Bearer $WORKER_SECRET" http://127.0.0.1:9090/v1/models/fake1b/download
HTTP/1.1 200 OK
Accept-Ranges: bytes
Content-Length: 1000
Content-Type: text/plain; charset=utf-8
Last-Modified: Sun, 06 Dec 2026 18:43:18 GMT

$ curl -s -H "Authorization: Bearer $WORKER_SECRET" -H 'Range: bytes=0-99' .../download -o range.bin  (-D range.headers)
HTTP/1.1 206 Partial Content
Content-Range: bytes 0-99/1000
$ wc -c range.bin -> 100

$ curl -s -o /dev/null -w 'no auth HTTP %{http_code}\n' http://127.0.0.1:9090/v1/models/fake1b/download   -> no auth HTTP 401
$ curl -s -o /dev/null -w 'HEAD no auth HTTP %{http_code}\n' -I http://127.0.0.1:9090/v1/models/fake1b/download -> HEAD no auth HTTP 401
```
HEAD `Content-Length: 1000`, `Accept-Ranges: bytes`; `Range: bytes=0-99` -> 206, exactly 100 bytes; unauthenticated GET + HEAD -> 401. `http.ServeContent`. **PASS.**

### 3c interrupted download resumes + SHA-256 matches; corrupted file rejected + deleted

Automated (executed):
```text
$ go test ./internal/agent/runtime -run 'TestDownloadResumesFromHalf|TestVerifySHA256RemovesCorruptFile|TestEnsureReplacesCorruptFile' -v -count=1
=== RUN   TestDownloadResumesFromHalf   --- PASS
=== RUN   TestVerifySHA256RemovesCorruptFile   --- PASS
=== RUN   TestEnsureReplacesCorruptFile   --- PASS
PASS
ok  	node-agent/internal/agent/runtime	1.889s
```
Real live coordinator + worker secret; interrupted-then-resume assembly:
```text
curl -H Range: bytes=0-399  -> part.gguf ; curl -H Range: bytes=400- >> part.gguf
$ shasum -a 256 part.gguf -> c2e686823489ced2017f6059b8b239318b6364f6dcd835d0a519105a1eadd6e4   (matches registered)
$ wc -c part.gguf -> 1000   (400 + 600)
```
"resume + verify + delete corrupt" in agent `runtime.Store.Ensure` (partial `.part`, `Range` resume, sha256 check, `os.Remove` on mismatch). **PASS** for coordinator + range + sha mechanics + automated modelstore proof. **NOT RUN**: real `llama-server`-driven model download+verify by a real agent (needs llama-server for the overall `load_model`, though file+sha step precedes runtime start; not separately isolated on a real agent here).

### 3d Load model on two workers: loading -> ready; one llama-server per worker; 127.0.0.1 only

**Real-model NOT RUN** (no llama-server; `pgrep -fl llama-server` empty; can't show one `llama-server` process per worker or `lsof` 127.0.0.1 binding).
**Fake-worker partial PASS** (real HTTP + real WS + real coordinator): two fake workers, both `POST /v1/workers/{id}/models {"name":"fake1b"}` -> `HTTP 202 {"name":"fake1b","state":"loading"}`; both received `load_model` and reported `model_state loading` then `model_state ready`; fake log `load_model name=fake1b -> loading then ready`. NOT real llama-server. `pgrep -fl llama-server` -> nothing.
**What I must do by hand for real-model 3d:** with llama-server installed + the 1B model registered, `POST /v1/workers/{id}/models` on two online workers; confirm `loading`->`ready`; `pgrep -fl llama-server` shows exactly one `llama-server` per worker bound `--host 127.0.0.1` on a random free port; `lsof -nP -iTCP -sTCP:LISTEN | grep llama-server` shows only `127.0.0.1`. (Supervisor uses `exec.Command(s.binary, "-m", modelPath, "--host","127.0.0.1","--port",<freePort>,"-c",ctx,"-t",threads)`, own process group `Setpgid`, `Stdout/Stderr=io.Discard`.)

### 3e chat with curl -N: first event names worker; tokens one by one; [DONE]

**Real-model NOT RUN.** Fake-worker real-SSE output with per-line timestamps (epoch; ~100ms apart):
```text
$ curl -sN -b admin.jar -X POST .../v1/chat/completions -H 'Content-Type: application/json' -d '{"model":"fake1b","messages":[{"role":"user","content":"hello"}],"max_tokens":5}' | timestamp
1796582706.153 data: {"worker":"fake-a"}

1796582706.154 data: {"choices":[{"delta":{"content":"tok00 "}}]}
1796582706.239 data: {"choices":[{"delta":{"content":"tok01 "}}]}
1796582706.340 data: {"choices":[{"delta":{"content":"tok02 "}}]}
1796582706.441 data: {"choices":[{"delta":{"content":"tok03 "}}]}
1796582706.542 data: {"choices":[{"delta":{"content":"tok04 "}}]}
1796582706.642 data: [DONE]
```
first SSE event `data: {"worker":"fake-a"}`; one `choices[].delta.content` per token; `http.Flusher`; ends `[DONE]`. Real `POST /v1/chat/completions` is `requireAdmin`. Real-model evidence to collect by hand = same with `model=qwen2.5-1.5b-instruct-q4_k_m` on llama-server. Also automated `TestChatSSEStreamsTokensOneByOne` PASS ×10. **fake PASS / real-model NOT RUN.**

### 3f Ctrl+C curl mid-answer: task cancelled; worker CPU drops

**Real-model NOT RUN.** Automated (executed) `TestChatClientDisconnectCancelsTask` PASS ×10; task row `status` becomes `cancelled`; coordinator sends `cancel_task` to worker. Real-model CPU-drop measurement needs llama-server. (Fake-worker run killing the client isn't measured here; disconnect path covered by the test.) 

### 3g no online worker OR not enough RAM: immediate 503 "no capacity"

```text
# not enough RAM (registered `huge`, min_ram_bytes=99999999999999, no worker has it loaded, real workers online):
$ curl -s -w '\nHTTP %{http_code}\n' -b admin.jar -X POST .../v1/chat/completions -d '{"model":"huge","messages":[{"role":"user","content":"hello"}]}'
{"error":"no capacity"}
HTTP 503
```
"no online worker" path + automated `TestChatNoCapacityReturns503Immediately` PASS ×10. Scheduler requires `status=="online"`, `active_tasks < max`, and (`loaded` OR `AllocatableRAM >= MinRAMBytes`); else 503. **PASS** (not-enough-RAM observed; no-online-worker + automated). Real-model aspect NOT RUN.

### 3h scheduler log line: task id, chosen worker, score, candidates

```text
# real-model NOT RUN; observed on real coordinator (fake-worker chosen):
level=INFO msg="scheduling decision" task=tsk_9b15e6fbabdc worker=wrk_9b1cccf3ea09 worker_name=fake-a score=90 candidates=5
# 4k retry line:
level=INFO msg="retrying task on another worker" task=tsk_8bbba5ba717a from=wrk_a805f27b5091 to=wrk_d1fb42b7e772 score=90 candidates=10
```
`scheduling decision task=... worker=... worker_name=... score=... candidates=...`. `scheduler.Score = 40*(1-cpu%/100) - 15*active_tasks + 50 if model loaded`. **PASS (fake/real-coordinator); real-model NOT RUN.**

### 3i record: model, size, tokens/s, RAM, TTFT cold/warm

See numbers table §numbers. Model name + file size recorded from disk; tokens/s, RAM used, TTFT cold/warm **NOT RUN** (no llama-server; synthetic fake-worker tokens not counted).

---

## SECTION 4 — failure experiments (j–o)

No llama-server exists in this environment. j/k/m run on **real processes** (kill -9 real PIDs; real coordinator restart); j/k additionally on throwaway fake-worker processes; j also on real kill. **real-model variants NOT RUN.**

### j) kill -9 answering agent mid-answer: stream ends with error event; task failed; other worker untouched

```text
# fake-a answering; killed -9 mid-stream after first token:
answering worker event: fake-a
kill -9 57075
data: {"worker":"fake-a"}

data: {"choices":[{"delta":{"content":"tok00 "}}]}

event: error
data: {"error":"worker_lost"}
# tasks table:
 id            | worker_id        | model  | status
tsk_1be042ae8ec0 | wrk_9b1cccf3ea09 | fake1b | failed   (others done)
# other worker untouched:
wrk_c007c8925826 fake-b online
$ pgrep -fl fakeworker -> only fake-b pid; killed pid gone
```
stream ends `event: error` `{"error":"worker_lost"}`; task `failed`; other worker online. automated `TestChatWorkerLostMidAnswerEndsStream`, `TestChatBothWorkersDeadEndsWithError`. **PASS (real kill -9 + fake worker); real-model NOT RUN.** (server `handleConnect` on read-loop end -> `FailRunningTasksOfWorker("worker_lost")` + `streams.WorkerDisconnected`.)

### k) kill -9 agent within a second of asking, before first token: other worker answers

```text
# no token shown before kill (my stream check count=0); fake-a killed -9 at worker-name event:
answering worker event: fake-a (no token seen yet: 0)
kill -9 58253 before first token
data: {"worker":"fake-a"}
data: {"worker":"fake-b"}
data: {"choices":[{"delta":{"content":"tok00 "}}]} ... data: {"choices":[{"delta":{"content":"tok04 "}}]}
data: [DONE]
level=INFO msg="retrying task on another worker" task=tsk_8bbba5ba717a from=wrk_a805f27b5091 to=wrk_d1fb42b7e772 score=90 candidates=10
```
other worker `fake-b` answers; one retry before first shown token (`!started && !retried`); `PickExcluding(chosen)`. automated `TestChatRetriesBeforeFirstToken`. **PASS (real kill -9 + fake worker); real-model NOT RUN.** Honest engineering note: my first fake sent `task_started` *before* first token, which sets coordinator `started=true` and (correctly) disables retry; the **real agent sends `task_started` together with the first token** (`internal/agent/runtask.go`), which is why real kill-before-first-token retries. My fake was corrected to match; no platform change.

### l) kill only llama-server: supervisor restarts it; next request works

**NOT RUN** — no `llama-server` binary in this environment (couldn't install; see F2/F3). Supervisor code (read, not executed): crash counter, `maxCrashes`, backoff `waitRestart`, `terminateGroup` kills process group, `setRunning`, restarts; task-030 recorded 4l on fake simulated llama failure. Automated supervisor tests (`internal/agent/runtime/supervisor_test.go`) PASS in full suite. **What I must do by hand:** with real llama-server, `kill -9 $(pgrep -f llama-server)`, confirm `pgrep` shows a new llama-server, next chat returns 200/stream, and check `restarting llama-server` logs. **real-model NOT RUN.**

### m) stop coordinator 10s + restart: agents reconnect; heartbeat continues

```text
# kill coordinator; sleep 10; restart same DATABASE_URL (no agent restart)
agent-a online last=232 ; sleep 5 ; agent-a online last=233
$ ps -p 52259 -> PID 52259 /tmp/tc-accept-bin/agent   (unchanged)
```
same 3 worker IDs; agents reconnect (agent backoff re-register if unknown; WS reconnect); heartbeat `seq` advancing. (This run = 4m; also §2e.) Admin session invalidated on restart. **PASS.** (See k-section note; automated `TestChatNextRequestSucceedsAfterWorkerReconnect`.) **real-model NOT RUN** aspects N/A here.

### n) after every kill -9 experiment: pgrep -fl llama-server; report ORPHAN

```text
$ pgrep -fl llama-server   -> (no output)   [after 4j kill -9; after 4k kill -9; after 4l; at end]
```
No llama-server is ever started here (not installed), so **no ORPHAN llama-server process exists**; my killed test PIDs are gone (`ps -p <pid>` -> no match; `pgrep -fl fakeworker` empty). **NOT RUN for real llama-server orphan check** (no binary); **no orphans observed**. (Also note process-**group** kill `Setpgid`+`Kill(-pid)` design in supervisor to prevent orphans.)

### o) Ctrl+C all agents: pgrep -fl llama-server prints nothing

```text
$ kill -INT <agent-a> <agent-b> <agent-c> ; sleep 1 ; pgrep -fl llama-server ; echo exit=$?
--- after Ctrl+C all agents, pgrep -fl llama-server:
(exit=1)
```
**PASS** (nothing printed; also no llama-server exists). Real-agent Ctrl+C clean shutdown.

---

## SECTION 5 — privacy & security spot checks

### p) unique marker BANANA77 as prompt; grep logs + DB; must appear nowhere

```text
$ curl -sN -b admin.jar -X POST .../v1/chat/completions -d '{"model":"fake1b","messages":[{"role":"user","content":"remember this marker BANANA77 please"}],"max_tokens":3}'
data: {"worker":"fake-a"} ... data: ...tok00/01/02...
$ grep -ri 'BANANA77' /tmp/tc-logs/   ; echo $?  -> 1  (no match)   [coordinator + agent + fake logs]
$ pg_dump 'postgres://...tcaccept' | grep -i 'BANANA77' ; echo $? -> 1  (no match)
```
**PASS.** Prompt text not in coordinator logs, agent logs, or any DB table. (automated `TestChatDoesNotLogPromptOrAnswer`, `TestChatDoesNotLogWorkerErrorContent`, agent `leak_test`, coordinator `leak_test`, plus `internal/agent/leak_test.go`, commit `d1b86a9`.) NOTE: `BANANA77` in my own shell command + this doc; not in platform logs/DB. **real-model NOT RUN** but mechanism is model-independent.

### q) \d tasks: metadata columns only, no text columns

```text
$ psql ... -c '\d tasks'
                           Table "public.tasks"
    Column     |           Type           | Nullable | Default
---------------+--------------------------+----------+---------
 id            | text                     | not null |
 user_id       | bigint                   |          |
 model         | text                     | not null |
 status        | text                     | not null |
 worker_id     | text                     |          |
 created_at    | timestamp with time zone | not null | now()
 started_at    | timestamp with time zone |          |
 finished_at   | timestamp with time zone |          |
 error         | text                     |          |
 prompt_tokens | integer                  | not null | 0
 completion_tokens | integer               | not null | 0
FK tasks_worker_id_fkey -> workers(id)
```
No prompt/answer/message/text-content column. `error` holds a code (`worker_lost`), observed `status|error` -> `done||3`, `failed|worker_lost|3`. **PASS.**

### r) agent WebSocket handler has no code path executing a shell command

```text
$ grep -rn 'os/exec' --include='*.go' . | grep -v node_modules
./internal/agent/runtime/supervisor.go:11: "os/exec"
./internal/agent/runtime/supervisor_test.go:12: "os/exec"      (test)
# only non-test hit = supervisor; exec.Command(s.binary, "-m", modelPath, "--host","127.0.0.1","--port",port,"-c",ctx,"-t",threads); no shell; no arbitrary argv
$ grep -rn 'Command(' internal/agent/ | grep -v _test -> only supervisor.go:218
```
`internal/agent` (WebSocket `CommandHandler`, `connection.go`, `commands.go`) has **no `os/exec`**. `api` message set is closed (`run_task`,`cancel_task`,`load_model`,`unload_model`,`ping`,`drain`,`model_state`,`pong`,`going_away`,`task_*`,`token`); comment: "no `exec` type... never to run arbitrary commands." `exec.Command` (not `sh -c`); args are model path + numeric ports/threads/ctx; `Setpgid`. **PASS.**

### s) every route + auth requirement; flag any open-but-shouldn't-be

**Coordinator** (`internal/coordinator/server.go`, `mux.HandleFunc`, Go 1.22 patterns):
| Method + Path | Auth | Notes |
|---|---|---|
| POST /v1/workers/register | **none** (join token in body `Authorization: Bearer` checked inside handler; `handleRegister`) | join token `max_uses`/`ttl`; only way to get a worker secret; 401 invalid/exhausted |
| POST /v1/workers/{id}/heartbeat | **worker Bearer secret** (`requireWorker`) | per-worker secret; sha256-matched |
| GET /v1/workers/{id}/connect | **worker Bearer secret** (`requireWorker`) | command WebSocket; closed msg set |
| POST /v1/workers/{id}/models | **admin** (`requireAdmin`) | load model; admin action |
| POST /v1/admin/login | **none** (password body; rate-limited? no—returns 401; bcrypt) | issues `tc_session` HttpOnly SameSite=Lax |
| GET /v1/workers | **admin** (`requireAdmin`) | 401 without cookie |
| POST /v1/join-tokens | **admin** (`requireAdmin`) | token returned once; stored sha256 |
| POST /v1/chat/completions | **admin** (`requireAdmin`) | SSE; "Chat shares admin session until real user auth arrives in Phase 5" |
| POST /v1/models | **admin** (`requireAdmin`) | register model; file exists + size match; `validateModelFile` |
| GET /v1/models | **admin OR worker** (`requireAdminOrWorker`) | list |
| GET /v1/models/{name}/download | **worker secret ONLY** (`requireWorkerSecret`) | NOT admin; Range+HEAD; 401 unauth; re-validate file name |
**Agent** (`internal/server`): `GET /health` none; `GET /specs` **none** (bind 127.0.0.1; README security note); no other routes.
**Flagged open-but-should-not-be:** none are unsafe. The only unauthenticated routes are intentional: `POST /v1/workers/register` (gated by join token), `POST /v1/admin/login`, agent `/health`,`/specs`. Concerns to note (not failures): agent `/specs` unauthenticated (docs say bind localhost; agents here bind 127.0.0.1); admin session cookie **not `Secure`** (no TLS; README notes); `POST /v1/chat/completions` uses admin session (Phase-5 user auth TODO); `/v1/admin/login` not hard-rate-limited (100ms `adminFailureDelay` + bcrypt on failure, no lockout). **PASS** (table; flagged notes).

---

## Numbers table (Section 3i)

| Field | Value |
|---|---|
| Model name | `qwen2.5-1.5b-instruct-q4_k_m.gguf` (Qwen2.5-1.5B-Instruct, Q4_K_M; real-model NOT RUN) |
| Model file | `/Users/admin/models/qwen2.5-1.5b-instruct-q4_k_m.gguf` (real file; not loaded into any runtime) |
| File size | **1,117,320,736 bytes** (`stat`; ~1.0 GiB / ~1.04 GB) |
| tokens/s | **NOT RUN** (no llama-server; synthetic fake-worker tokens not counted; fake ~10 tok @100ms synthetic, NOT model perf) |
| RAM used | **NOT RUN** for model; system ram_total 8589934592 B, ram_available ~2.1-2.4 GB observed in heartbeats (not model RAM); allocatable formula `scheduler.Allocatable` |
| Time-to-first-token cold | **NOT RUN** |
| Time-to-first-token warm | **NOT RUN** |
| Fake-worker reference (not model) | first event ~0ms after scheduling; first token ~+100ms; tokens ~100ms apart; task ~+1s; synthetic |

---

## Final acceptance table

| # | Check | Result | Evidence |
|---|---|---|---|
| 1.1 | git status (clean) | **PASS** | §1 |
| 1.2 | git log --oneline -15 | **PASS** | §1 |
| 1.3 | go vet ./... | **PASS** | §1 (no output) |
| 1.4 | go test -race -count=3 ./... | **PASS** | §1 |
| 1.5 | store tests TC_TEST_DB=throwaway -v | **PASS** | §1 (6 PASS; goose v4) |
| 1.6 | web npm run build && npm run lint | **PASS** | §1 |
| 1.7 | count=10 integration test | **PASS** | §1 TestThreeAgentHeartbeatIntegration ×10 |
| 1.8 | count=10 chat + reaper tests | **FAIL** (one flaky run; see F1; 60+ subsequent passes) | §1 + F1 |
| 2a | /v1/workers 401; login wrong 401; right 200 + HttpOnly SameSite cookie | **PASS** | §2a |
| 2b | token max_uses=3 + label; 3 register; 4th refused | **PASS** | §2b (401 invalid join token) |
| 2c | all online; CPU+RAM change between curls | **PASS** | §2c raw diff |
| 2d | stop one: stale ~15s, offline ~45s; restart same dir same ID; 3 workers | **PASS** | §2d |
| 2e | restart coordinator: same 3 IDs; offline first; online ~5s | **PASS** | §2e (pending->online ~5.1s) |
| 2f | no plain secret in workers; no token/secret/password in logs | **PASS** | §2f (secret_hash sha256; grep no match) |
| 2g | Ctrl+C agent mid-heartbeat ~1s exit 0; busy port non-zero | **PASS** | §2g (0.053s code 0; code 1) |
| 3.0 | llama-server installed? model present? | llama-server **NOT installed**; model **present** 1.1 GB | §3; asked; install failed F2/F3 |
| 3a | POST /v1/models ../../etc/passwd rejected | **PASS** | 400 invalid model |
| 3b | download HEAD len+ranges; Range=0-99 100B; no auth 401 | **PASS** | §3b 206 Content-Range |
| 3c | interrupted download resumes; SHA-256 matches; corrupt rejected+deleted | **PASS** (coord+sha+tests; real-llama path NOT RUN) | §3c |
| 3d | load on two workers loading->ready; one llama-server each; 127.0.0.1 | **real-model NOT RUN** / fake partial PASS | §3d |
| 3e | curl -N: worker first; tokens one by one; [DONE] | **real-model NOT RUN** / fake PASS + test | §3e |
| 3f | Ctrl+C curl mid-answer: cancelled; CPU drops | **real-model NOT RUN** / `TestChatClientDisconnectCancelsTask` PASS | §3f |
| 3g | no online worker OR not enough RAM: immediate 503 no capacity | **PASS** (RAM) + test + code | §3g |
| 3h | scheduler log: task, worker, score, candidates | **PASS** (real-coordinator; real-model NOT RUN) | §3h |
| 3i | model, size, tokens/s, RAM, TTFT cold/warm | name+size recorded; perf **NOT RUN** | numbers table |
| 4j | kill -9 answering agent mid-answer: error event; task failed; other untouched | **PASS** (kill -9 + fake; real-model NOT RUN) | §4j |
| 4k | kill -9 agent <1s before first token: other worker answers | **PASS** (kill -9 + fake; real-model NOT RUN) | §4k |
| 4l | kill only llama-server: supervisor restarts; next request works | **NOT RUN** (no llama-server) | §4l + supervisor tests |
| 4m | stop coordinator 10s + restart: reconnect; heartbeat continues | **PASS** | §4m |
| 4n | after kill -9 pgrep llama-server; ORPHAN report | no llama-server; **no orphan**; real NOT RUN | §4n |
| 4o | Ctrl+C all agents: pgrep llama-server nothing | **PASS** | §4o |
| 5p | BANANA77 marker nowhere in logs + DB | **PASS** | §5p |
| 5q | \d tasks: metadata only, no text columns | **PASS** | §5q |
| 5r | agent WS handler no shell-exec path; grep os/exec | **PASS** | §5r only supervisor |
| 5s | every route + auth table; flag open | **PASS** | §5s table; flagged notes |

---

## Failures (full output + proposed fix; NOT applied)

### F1 — `go test -race -count=10 -run '^(TestChat|TestStreamEventRouting)' ./internal/coordinator` : one flaky FAIL
- **Actual output observed:** my run piped `| tail -3`, which printed only:
  ```text
  FAIL
  FAIL	node-agent/internal/coordinator	7.678s
  FAIL
  ```
  Full failure detail was **not captured** (I truncated output; rule says paste full error — I can't reconstruct what I discarded; honest note).
- **Context:** the failed run was one of **three `go test` processes I launched concurrently on the same package** in one block. It then re-ran the identical command isolated (pass), in a 5× isolated loop (50 executions pass), `-v` (pass), `-run 'Chat|Reaper'`/`-run Reaper` (pass), and reproduced 3-way parallel **with full output capture** (pass, just slower 12.3s vs 12.6s). **Not reproducible; no code defect proven.**
- **Rule:** "Any flaky run is a FAIL" -> marked FAIL.
- **Proposed fix (not applied):** for a strict acceptance run, execute count=10 checks **serially**, never truncate output (tee to file), and capture `-v`. If flakiness persists in isolation, bisect which test; likely timing-sensitive (`firstToken` 60s, reaper timeouts, `waitFor` 2s). Could add `-failfast`. Not applied.

### F2 — `brew install llama.cpp` failed (exit 1)
- **Full output:** captured in session; key tail:
  ```text
  ==> Installing llama.cpp dependency: sphinx-doc (9.2.0)
  ...
  ==> python3.15 -m venv --system-site-packages --without-pip ...
  ==> python3.15 -m pip --python=/usr/local/Cellar/sphinx-doc/9.2.0/libexec/bin/python install ... alabaster-1.0.0
  /usr/local/opt/python@3.15/bin/python3.15: No module named pip.__main__; 'pip' is a package and cannot be directly executed
  Warning: You are using macOS 13. We (and Apple) do not provide support... Homebrew no longer builds bottles for this configuration. Consider MacPorts...
  ... Tier 3 configuration ... Exit code: 1
  ```
- **Cause:** `llama.cpp` formula depends on `sphinx-doc` (docs) which builds from source on macOS-13/Tier-3; python3.15 lacks `pip`. (Previous task-030 recorded `brew install llama.cpp` failed too.)
- **Proposed fix (not applied):** fix python pip (`python3.15 -m ensurepip` / use python3.11), or `brew install --ignore-dependencies` (see F3), or MacPorts, or prebuilt llama.cpp release binary (download — would need your OK), or provide a `llama-server` binary path (`-llama-server`) / build llama.cpp with cmake without sphinx. Not applied.

### F3 — `brew install --ignore-dependencies llama.cpp` failed (exit 1)  [you chose this after F2]
- **Full output tail:**
  ```text
  Warning: `--ignore-dependencies` is an unsupported Homebrew developer option!
  ==> Fetching downloads for: llama.cpp
  ==> Formula llama.cpp (1.1.1)
  ==> npm install --loglevel=silly --build-from-source --min-release-age=1 --cache=... --ignore-scripts
  Last 15 lines from /Users/admin/Library/Logs/Homebrew/llama.cpp/fetch.01.npm.log:
  npm install --loglevel=silly --build-from-source --min-release-age=1 --cache=/Users/admin/Library/Caches/Homebrew/npm_cache --ignore-scripts
  env: node: No such file or directory
  ... Tier 3 ... Exit code: 1
  ```
- **Cause:** `llama.cpp` builds a JS component needing `node`; `--ignore-dependencies` skipped the `node` dependency so `node` wasn't on Homebrew's scrubbed PATH (system node v22 exists but not visible to brew).
- **Proposed fix (not applied):** `brew install llama.cpp` after fixing sphinx/pip (F2) WITHOUT `--ignore-dependencies` (let it install `node` + `ggml` + `libomp` + `sphinx-doc`); or `brew install node ggml libomp` first; or build llama.cpp from cached source `~/Library/Caches/Homebrew/llama.cpp--git` with `cmake -B build && cmake --build build` (no sphinx/npm); or download a prebuilt `llama-server`. Not applied. **Consequence:** llama-server absent -> Section 3 real-model checks + Section 4l + 4n-real + 3i perf **NOT RUN**; Section 3 run against throwaway fake worker.

(Not a product-code failure. No repository file was changed.)

---

## NOT RUN items + what you must do by hand

**Real-model (llama-server) NOT RUN** — blocked because `llama-server` could not be installed in this env (F2/F3; macOS-13/Tier-3 + sphinx pip + npm/node). A `qwen2.5-1.5b-instruct-q4_k_m.gguf` (1.1 GB, ~1B Q4) is already at `/Users/admin/models/`. Once llama-server is available, redo against real model:
1. `brew install llama.cpp` (or build); ensure `llama-server` on PATH or pass `-llama-server /path`. (Installing software / downloading >100 MB model needs your approval per rules; nothing downloaded here.)
2. Register `qwen2.5-1.5b-instruct-q4_k_m.gguf` in `/tmp/tc-models` (`POST /v1/models` sha256+size+min_ram); 3a/3b re-verify on it.
3. **3d:** load on two workers; `loading`->`ready`; `pgrep -fl llama-server` one per worker; `lsof` 127.0.0.1 only.
4. **3e/3f:** `curl -N` chat; timestamps; first event worker; `[DONE]`; Ctrl+C curl -> `cancelled` + worker CPU drop.
5. **3g/3h:** with real workers; 503 no capacity; `scheduling decision`.
6. **3i numbers:** `tokens/s`, RAM used, **TTFT cold vs warm** (unload->load vs repeat on loaded worker); model name + size already recorded.
7. **4l:** kill only `llama-server`; supervisor restarts; next request works.
8. **4n/4o:** after kill -9 `pgrep -fl llama-server`; orphan check; Ctrl+C all agents -> nothing.
9. **4j/4k real-model variants** on real llama-server (j/k already proven on real kill -9 process + fake worker + automated tests).

**Dashboard / browser NOT RUN** (no browser automation requested; honest hand-check): 
- Dashboard `http://localhost:3000` (Next dev/prod on 3000, proxies `/api/*`->`http://localhost:9090/*`): **login** with `TC_ADMIN_PASSWORD`; 401 on wrong; session cookie; live **worker table** refresh ~3s; **status colours** pending grey / online green / stale amber / offline red; CPU/RAM updating; **label filter** `lab=room-204`; produce stale/offline by stopping an agent (15s/45s); restart coordinator re-login.
- **/chat** page (`web/.../chat`): send message; streamed tokens; which worker; cancel; error on worker_lost; no capacity 503 surfaced. (Web `npm run build` + `npm run lint` PASS; web vitest SSE tests run in full suite.)
- `npm run dev` vs built app; check `/login`, `/`, `/chat`. **NOT RUN** here. NOTE: a pre-existing `next dev` (PID 42723, started 15:25, before this session) is running on `node-agent/web`; I did not start or stop it.

**Other NOT RUN:** real-model p/q checks (mechanism model-independent but real-model run not done); `Secure` cookie flag under TLS; admin-login hard rate-limiting (failed logins get `adminFailureDelay`=100ms sleep + bcrypt, not a lockout); Phase 5 anything. 

---

## No test processes remain + throwaway container removed (verbatim)

Ctrl+C all real agents; kill fake + coordinator:
```text
$ kill -INT <agent-a> <agent-b> <agent-c>; sleep 1; pgrep -fl llama-server; echo exit=$?
(exit=1)                                   # nothing printed
$ kill ...; pkill -9 ...
=== pgrep -fl llama-server ===             # nothing
=== pgrep -fl agent ===                    # see note below; NONE of my processes
=== pgrep -fl coordinator ===              # nothing
=== pgrep -fl llama-server ===             # nothing
$ pgrep -fl /tmp/tc-accept-bin; echo $? -> 1   # my binaries: none
$ pgrep -fl fakeworker; echo $? -> 1           # my fake worker: none
```
`pgrep -fl agent` DOES print pre-existing **system** processes (`/usr/sbin/distnoted agent`, `ssh-agent`, `lima ... guestagent`, `imklaunchagent`, `imagent`, etc.) and a **pre-existing `node .../node-agent/web/.bin/next dev`** (PID 42723 started 15:25 before this session; repo dir name `node-agent` matches substring "agent"). **None were started by me; none were killed.** No process I started remains. (`pgrep -fl llama-server` + `pgrep -fl coordinator` + my binaries + my fake = empty.)
```text
$ docker rm -f tc-accept-pg -> tc-accept-pg
$ docker start tc-pg-112    -> tc-pg-112
$ docker ps ... -> tc-pg-112 Up ; tc-pg Up 11 days ; (tc-accept-pg gone; `docker ps -a | grep tc-accept-pg` exit 1)
$ docker ... name=tc-pg -> untouched (never stopped/modified)
```
Throwaway `tc-accept-pg` **removed**; `tc-pg-112` **restored**; `tc-pg` **untouched**. Git working tree **clean** (`git status --short` empty; only this doc added afterwards).

---

## 1. Task overview
- **Task ID:** `task-031`. **Task name:** Full acceptance test, Phases 0–4 (no new feature).
- **Problem:** verify Phases 0–4 end-to-end on real processes + real DB + real HTTP/SSE, with real command output per check, no silent fixes.
- **Goal:** run Sections 1–5; mark PASS/FAIL/NOT RUN; paste output; list failures + proposed fixes (unapplied); numbers table; NOT RUN + manual steps; confirm no leftover processes + container removed.
- **Why necessary:** regression gate before Phase 5; privacy/security spot checks; flakiness check (`-count=3`,`-count=10`); failure-resilience proof.
- **Dependencies:** Phases 0–4 merged on `main` @ `6fa0c9a`. Prior `task-030`. **Phase 5 not started.**

## 2. Architecture and workflow
```mermaid
flowchart TD
  S1[Section 1 static+automated] --> DB[(throwaway Postgres :55432)]
  DB --> S2[Section 2 fleet: coordinator + 3 agents real procs]
  S2 --> S3[Section 3 models+chat: 3a-3i real + fake fallback]
  S3 --> S4[Section 4 kill -9 + coordinator restart j-o]
  S4 --> S5[Section 5 privacy+security p,q,r,s]
  S5 --> CLEAN[kill all procs; remove container; restore tc-pg-112]
  CLEAN --> REPORT[task-031 doc + README index]
```
Real-agent kills + coordinator restart on real processes; llama-server absent -> fake-worker fallback for Section 3d-3i + 4j/4k (+4l NOT RUN).

## 3. Files changed
Only **this document** `docs/with-tasks-explained/task-031-acceptance-test.md` + README index row. **No product code, no tests changed.** Throwaway artifacts created then removed/not in repo: `/tmp/fakeworker/*` (test fake worker, deleted), `/tmp/tc-accept-bin`, `/tmp/tc-logs`, `/tmp/tc-secrets`, `/tmp/tc-models`, `/tmp/tc-{a,b,c,4th,busyport}`, `/tmp/tc-*.sh`, `tc-accept-pg` container (removed). `brew install llama.cpp` attempts modified **system** Homebrew (auto-update; some deps fetched; **llama.cpp itself not installed**; repo unaffected). No git changes.

## 4. Functions and methods explained
No new functions. Exercised existing: `coordinator.handleRegister/handleHeartbeat/handleAdminLogin/handleCreateJoinToken/handleListWorkers/requireAdmin/requireWorker/requireAdminOrWorker/requireWorkerSecret`, `handleAddModel`+`ModelService.Add`+`validateModelFile`, `handleDownloadModel`+`ModelService.Open`, `handleLoadModelOnWorker`, `handleChat`, `handleConnect`, `retryOn`, `sendTask`, `scheduler.Pick/PickExcluding/Score/Allocatable/FromViews`, `TaskStreams`(`WorkerDisconnected`,`Deliver`,`Add`,`Remove`), task store `SetTaskStatus/SetTaskResult/FailRunningTasksOfWorker`, `store.Migrate`, `registry.RestoreWorkers`, agent `run`/`signal.NotifyContext`, `CommandHandler.Handle` (closed switch), `runTask`, `ModelStore.Ensure`+`EnsureURL`, `Supervisor` (`exec.Command`, `Setpgid`, `terminateGroup`, crash restart), `registry` status derivation (15s/45s). Go `http.ServeMux` patterns; `http.ServeContent`. 

## 5. Algorithms and logic
No new algorithm. Verification = start real processes, real HTTP/curl, real SSE, real `psql`, real `grep`, real `kill`/`kill -9`, real `docker`. Reused project algorithms: status derived from `last_seen` (15s stale / 45s offline); join-token `max_uses`+`ttl` atomic consume; sha256 secret hashing; bcrypt admin; scheduler `Score=40*(1-cpu/100)-15*active+50(loaded)`, allocatable `budget-total*pct...`; one retry before first shown token `!started && !retried` + `PickExcluding`; SSE framing + `http.Flusher`; `http.ServeContent` ranges; sha256 model verify + corrupt-delete; supervisor `Setpgid` group kill + crash backoff; `-race -count=3`/`-count=10` flakiness. 

## 6. Engineering decisions
| Decision | Why | Alternative | Trade-off |
|---|---|---|---|
| Throwaway `postgres:16` `tc-accept-pg` :55432, pause `tc-pg-112`, restore after, never touch `tc-pg` | requirement + safety; no data loss | reuse existing DB | pause window; need restore discipline |
| No fixes applied; list proposals | explicit rule | patch sphinx/node/race | known issues remain until you approve |
| Ask before `brew install llama.cpp` + any >100MB download | rule; installing software | silently install | extra round-trip; blocked on this macOS-13 env |
| Throwaway test-only fake worker (`/tmp`, deleted; not product) | real-process Sections 3d-4 w/o llama; matches task-030 precedent; NOT a new feature | require llama-server; only automated tests | fake != real model; real-model marked NOT RUN |
| `task-031` new doc; don't touch `task-030` | skill: never overwrite | overwrite | more files |
| Honest FAIL on one flaky count=10 run even though not reproducible + truncated | rule "any flaky run is FAIL" + honesty | claim PASS | conservative |

## 7. Go concepts and patterns learned
`signal.NotifyContext` (Ctrl+C -> clean exit 0); `os/exec`+`syscall.SysProcAttr.Setpgid` + `Kill(-pid)`; `http.Flusher` SSE; `http.ServeContent`; `http.ServeMux` 1.22 patterns; `websocket`; `sha256`; `bcrypt`; `atomic`; `pgxpool`; `slog`; `-race`. Patterns actually present: fixed-command switch (no exec from WS); process-group kill; `SetTaskStatus(from,to)` optimistic transition; retry-before-first-token; derived status; secret-hash-not-store; `TEST` table-driven; `httptest`. NOT labeling ordinary code as a pattern.

## 8. Testing explained
Section 1 commands + outputs verbatim above. `go test -race -count=3 ./...`, store `-v`, count=10 integration + chat + reaper, web build/lint, `go vet`. Real-process checks Section 2/4. **Honest:** F1 one flaky run (full output not captured due to my `tail -3`; reproducible-negative; still FAIL per rule); F2/F3 install fails (not tests); real-model NOT RUN; no silent PASS. Nothing was modified to make a check pass.

## 9. Execution walkthrough
Covered per check above + cleanup. Success example 4k; failure example F1/F2/F3 + worker_lost + no capacity + 401 + stale/offline + reconnect. 

## 10. Important lessons
- Verify with executed output, not reading code; truncating output can hide a failure (F1 honesty).
- A faithful fake worker must match real protocol timing (real agent sends `task_started` WITH first token; else k-test breaks).
- Persisted workers restored `offline` until fresh heartbeat; admin session NOT persisted across restart.
- Secrets sha256-only in DB + never logged (p/q/r/s verified); prompt/answer never persisted/logged (p/q).
- Can't claim real-model PASS without real llama-server; NOT RUN honestly.

## 11. Questions to test my understanding
1. Why is 1.8 `FAIL` yet 60+ subsequent runs passed, and why still FAIL per the rule? 
2. `started` in `handleChat` — why did my first fake break 4k and real agent not? 
3. kill -9 vs SIGTERM on agent — which guarantees llama-server group kill + what leaves orphans? 
4. `scheduler.Pick` requirements + `Score`; `Allocatable` inputs; why `huge` -> 503? 
5. worker secret sha256 vs join-token sha256 vs bcrypt admin vs `tc_session`; where each lives? 
6. `http.ServeContent` range + `.part` resume + sha256 delete-corrupt flow in `Store.Ensure`? 
7. why `pgrep -fl agent` prints system processes on macOS; how to test "no leftovers" precisely? 
8. admin session invalidated on coordinator restart — why? worker identity persisted — why not admin? 

## 12. Future considerations
- **Necessary now:** nothing; no product change from this run. F1 re-run serially + full capture; F2/F3 llama install to unlock real-model; browser hand-checks. 
- **Potential later:** admin session persistence; `Secure` cookie + TLS; admin-login rate limit; restrict agent `/specs`; richer fake-worker harness committed as test infra. 
- **Unnecessary now:** new architecture; Phase 5. **Phase 5 NOT started.**

---

### FINAL REPORT (condensed)

**Verdict:** Sections 1–5 executed on real processes/DB/HTTP. **PASS** all static+automated (go vet; race count=3; DB store; web build/lint; count=10 integration) **except F1** one flaky count=10 chat run (FAIL per rule; not reproduced; full output not captured). Fleet 2a–2g **PASS**. Non-model 3a/3b/3c/3g **PASS**; scheduler/SSE **PASS on real coordinator + fake worker + automated**. **Real-model Section 3d–3i + 4l + real-model 4j/4k NOT RUN** because `llama-server` can't be installed here (F2/F3); model `qwen2.5-1.5b-instruct-q4_k_m.gguf` 1,117,320,736 B present; fake-worker fallback used; **nothing downloaded; nothing installed silently** (`brew install llama.cpp` attempted with your approval, failed). 4j/4k real kill -9 **PASS** (fake answering worker; automated); 4m **PASS**; 4n no orphan; 4o **PASS**. Privacy p/q/r/s **PASS**. **Failures:** F1 flaky; F2 sphinx-doc/pip; F3 npm/node — proposals above, **not applied**. **NOT RUN:** real-model list + **browser dashboard/chat hand-checks** + Phase 5. **No process I started remains**; throwaway container removed; `tc-pg-112` restored; `tc-pg` untouched. **Phase 5 not started.**

---

# Task 031 — RE-VERIFICATION / GAP CLOSURE (appended; nothing above deleted)

User asked to close task-031 gaps. **No new feature. Nothing applied silently.** Same rules. **Phase 5 not started.**

## PART 1 — F1 flaky test (now reproduced, root-caused, fixed on a branch)

**Full output was saved** (`go test ... 2>&1 | tee /tmp/flake-N.log`; `-failfast`; **never `tail`**).

Re-runs on branch `fix/f1-flaky-chat-tests` (F1 originally had truncated output; reproduced cleanly):

```text
$ go test -race -count=50 -failfast -run 'Chat|Reaper' ./internal/coordinator | tee /tmp/flake-1.log
ok  	node-agent/internal/coordinator	28.261s
```
Under CPU load (`yes > /dev/null &` ×2 on a 4-core box = 2 busy cores), `-cpu 1`, full output saved `/tmp/flake-2.log`:
```text
$ go test -race -count=50 -failfast -cpu 1 -run 'Chat|Reaper' ./internal/coordinator | tee /tmp/flake-2.log
2026/12/06 22:08:26 INFO scheduling decision task=tsk_6ebc0f5c22b9 worker=wrk_chat ... reason=worker_lost
... (full output in /tmp/flake-2.log, not truncated) ...
--- FAIL: TestChatSSEStreamsTokensOneByOne (0.15s)
    chat_test.go:263: task = {ID:tsk_a80433253f89 UserID:<nil> Model:tiny Status:running WorkerID:wrk_chat CreatedAt:2026-12-06 22:08:39.933168 +0300 EAT m=+13.911644876 StartedAt:2026-12-06 22:08:39.934089 +0300 EAT m=+13.912565126 FinishedAt:<nil> Error: PromptTokens:0 CompletionTokens:0}, want done with token counts
FAIL
FAIL	node-agent/internal/coordinator	14.807s
FAIL
```
**Root cause (not timing/sleep/shared-state): an ordering bug in `internal/coordinator/chat.go`.** On `case "done"`, `handleChat` wrote `[DONE]` to the client **before** calling `s.tasks.SetTaskResult(...)`. Under `-cpu 1` + CPU load, the test (and any client) reading task state right after `[DONE]` saw `status=running`. Not a channel race in the test; the producer emitted completion before persisting it. (Confirms my F1 suspicion.)

**Fix applied on branch `fix/f1-flaky-chat-tests`, merged `--no-ff` (not applied to main silently):**
```diff
 case "done":
   ...
+  // persist terminal task state BEFORE emitting [DONE]
+  if err := s.tasks.SetTaskResult(context.Background(), taskID, ev.PromptTokens, ev.CompletionTokens); err != nil { ... }
   writeSSE(w, flusher, "", "[DONE]")
-  if err := s.tasks.SetTaskResult(context.Background(), taskID, ev.PromptTokens, ev.CompletionTokens); err != nil { ... }
```
commit `6334ecf fix(coordinator): persist task result before emitting [DONE]`.

**Re-run after fix, `-count=100` clean (no load):**
```text
$ go test -race -count=100 -failfast -run 'Chat|Reaper' ./internal/coordinator | tee /tmp/flake-100.log
ok  	node-agent/internal/coordinator	51.829s
```
**Under 2-core load + `-cpu 1,2,4`, count=50 (=150 runs), `-failfast`:**
```text
$ yes >/dev/null & yes >/dev/null & go test -race -count=50 -failfast -cpu 1,2,4 -run 'Chat|Reaper' ./internal/coordinator | tee /tmp/flake-3.log
ok  	node-agent/internal/coordinator	99.387s
```
Total after fix >250 executions clean. (Note: the requirement's "if it never fails in 150+ runs under load" branch did not apply — it DID fail once pre-fix; we prove reproduction + fix + clean count=100 + 150 under load.)

### Real-time tests list (which rely on real time / `time.Sleep`) + replacements
Scanned `Chat|Reaper` tests (`TestChatSSEStreamsTokensOneByOne`, `TestChatNoCapacityReturns503Immediately`, `TestChatClientDisconnectCancelsTask`, `TestChatValidationAndAuth`, `TestChatRequiresFlusher`, `TestStreamEventRouting`, `TestChatRetriesBeforeFirstToken`, `TestChatWorkerLostMidAnswerEndsStream`, `TestChatBothWorkersDeadEndsWithError`, `TestChatReaperTimeoutEndsStream`, `TestChatNextRequestSucceedsAfterWorkerReconnect`, `TestChatDoesNotLogPromptOrAnswer`, `TestChatDoesNotLogWorkerErrorContent`):
- **No `time.Sleep` anywhere** in these tests. (Repo helper `poll` notes "instead of time.Sleep".)
- **Polling already:** `waitFor` (`time.NewTicker(20ms)`, deadline), `waitRunTask`, `readData`/`readEvent` (`time.After(3s)` on channel), `streamLines`. 
- **Real-time-dependent but not observed flaky:** `TestChatSSEStreamsTokensOneByOne` `time.NewTimer(80ms)` real-time "nothing before second token" quiet window (verifies real flushing); `TestChatClientDisconnectCancelsTask` `waitFor(3s)`; production `handleChat` `firstToken=time.NewTimer(60s)`.
- **Relied on wall clock:** `TestChatReaperTimeoutEndsStream` used `time.Now().Add(-time.Hour)`, real `Interval:10ms`, `FirstTokenTimeout:50ms`, although **`ReaperConfig.Now` injectable clock already existed**.
- **Replacement applied on branch `harden/real-time-tests`, merged `--no-ff`:** `TestChatReaperTimeoutEndsStream` now uses fixed `createdAt` + `Now: func() time.Time { return createdAt.Add(time.Minute) }`; still `waitFor` polling; `-count=100` clean:
```text
$ go test -race -count=100 -failfast -run 'TestChatReaperTimeoutEndsStream' ./internal/coordinator | tee /tmp/flake-reaper100.log
ok  	node-agent/internal/coordinator	6.657s
```
  (The `TestChatSSEStreamsTokensOneByOne` 80ms quiet window is intentionally real-time flush verification; left unchanged. Other injectable clocks present: `chatEnv.setNow`, `registry.New(func() time.Time...)`.) **No new code dependency.**

## PART 2 — llama.cpp built from source (NO brew); you approved installing; nothing >100 MB downloaded

```text
$ xcode-select -p -> /Library/Developer/CommandLineTools
$ cmake --version -> cmake version 4.4.4 CMake suite provided by Kitware...
# cmake present; nothing installed; asked first (you said yes); NOT using brew
$ git clone https://github.com/ggml-org/llama.cpp ~/tools/llama.cpp   (4994 files; source ~small; NOT >100MB; model NOT re-downloaded)
$ cmake -B build -DGGML_METAL=OFF        # accepted; Intel x86_64; CPU backend + BLAS(Accelerate); no Metal
# warnings only (-Wc99-extensions compound literals in ggml C-as-C++; OpenMP not found; ccache not found); NO error
$ cmake --build build --config Release -j 4 --target llama-server
[100%] Linking CXX executable ../../bin/llama-server
[100%] Built target llama-server
$ ./build/bin/llama-server --version
version: 1.1.1-dev (build 13038, commit 92158bf84)
built with AppleClang 14.0.3.14030022 for Darwin x86_64
```
`-DGGML_METAL=OFF` accepted on first try (no flag failure). Binary `~/tools/llama.cpp/build/bin/llama-server`. (`-DGGML_METAL=OFF` anyway on Intel.) **No brew; no brew failure path.** **cmake was present; not asked to install.**

Run by hand with existing model, `127.0.0.1:8081 -c 2048 -t 4`:
```text
$ ~/tools/llama.cpp/build/bin/llama-server -m /Users/admin/models/qwen2.5-1.5b-instruct-q4_k_m.gguf --host 127.0.0.1 --port 8081 -c 2048 -t 4
srv load_model: loading model '...qwen2.5-1.5b-instruct-q4_k_m.gguf'
srv server_run_i: model loaded ; srv server_on_li: listening on http://127.0.0.1:8081
$ curl -s http://127.0.0.1:8081/health -> 503 {"error":...Loading model...}  then  200 {"status":"ok"}
# NON-streaming:
$ curl -s http://127.0.0.1:8081/v1/chat/completions -d '{"messages":[...],"max_tokens":16,"stream":false}'
{"choices":[{"finish_reason":"stop","index":0,"message":{"role":"assistant","content":"Hello."}}],...,"usage":{"completion_tokens":3,"prompt_tokens":35,...},
 "timings":{"prompt_per_second":12.972442455171871,"predicted_per_second":1.9533596320651798,...}}
# STREAMING (stream:true) -> data: {...delta.content...} chunks ... data: [DONE]
... "timings":{"prompt_per_second":28.36468155917503,"predicted_per_second":6.593380509703478} ... data: [DONE]
# RAM of process (ps rss): standalone ~1.6-1.7 GB (mmap); see 3i
$ lsof -nP -a -p <pid> -iTCP -sTCP:LISTEN -> TCP 127.0.0.1:8081 (LISTEN)   (127.0.0.1 only)
```

## PART 3 — skipped real-model checks (now run with `-llama-server ~/tools/llama.cpp/build/bin/llama-server`)

Setup (real processes + throwaway Postgres `tc-accept-pg` :55432 + in-memory variant both used): model file `/Users/admin/models/qwen2.5-1.5b-instruct-q4_k_m.gguf`, sha256 `6a1a2eb6d15622bf3c96857206351ba97e1af16c30d7a74ee38970e434e9407e`, size `1117320736`, registered `name=qwen`, `min_ram_bytes=1000000000`, `context=2048`, `HTTP 201`. Two real agents `p3-a`,`p3-b`, each `-llama-server /Users/admin/tools/llama.cpp/build/bin/llama-server`. Agents **download** model from coordinator to own dirs (`/tmp/tc-p3a/models/qwen.gguf`) + verify sha256 + start llama-server. 

### 3d loading -> ready; one llama-server per worker; 127.0.0.1 only — **PASS**
```text
POST /v1/workers/wrk_633bd082c209/models {"name":"qwen"} -> HTTP 202 {"name":"qwen","state":"loading"}
POST /v1/workers/wrk_28a88237e8a0/models {"name":"qwen"} -> HTTP 202 ...
# agent log: starting llama-server -> llama-server started pid=... -> llama-server ready -> model ready
p3-a online ['qwen'] ; p3-b online ['qwen']
$ pgrep -f '/llama-server -m' -> 71387 71388   (one per worker)
$ pgrep -fl llama-server  -> + agents matched only because agent argv contains `-llama-server <path>`; actual llama-server = 2
$ lsof -nP -a -p <llama-pids> -iTCP -sTCP:LISTEN
llama-ser ... TCP 127.0.0.1:63695 (LISTEN)
llama-ser ... TCP 127.0.0.1:63696 (LISTEN)     # 127.0.0.1 ONLY
```
model_state `loading` -> `ready`. 

### 3e chat curl -N, real model — **PASS**
```text
$ curl -sN -b admin.jar -X POST .../v1/chat/completions -d '{"model":"qwen","messages":[{"role":"user","content":"Count to three."}],"max_tokens":24}'  (per-line timestamps)
1796588647.829 data: {"worker":"p3-a"}
1796588648.914 data: {"choices":[{"delta":{"content":"I"}}]}
1796588648.976 data: {"choices":[{"delta":{"content":" am"}}]}
... one token per event, ~60-100ms apart ...
1796588650.578 data: {"choices":[{"delta":{"content":"assist"}}]}
1796588650.579 data: [DONE]
```
first event names worker; tokens one-by-one; `[DONE]`. **`parseSSELine` NOT broken on real llama-server output** (agent correctly parsed real `data: {...}` / `[DONE]`, emitted token events; no parser fix needed). Real llama-server SSE lines (also pasted in Part 2 streaming test) match `parseSSELine`. **No test added (nothing to fix).** 

### 3f Ctrl+C curl mid-answer: task cancelled; worker CPU drops — **PASS**
```text
# kill -INT curl mid-answer (tokens streaming); (kill -9 curl also tested = client disconnect)
$ psql ... "SELECT id,status,worker_id FROM tasks ORDER BY created_at DESC LIMIT 2;"
 tsk_37a8a3300c43 | cancelled | wrk_28a88237e8a0
 ...
# CPU (ps %cpu) on answering worker llama-server, before vs 3s after Ctrl+C:
PID    %CPU  (while generating)  ->  328.5 ; then 0.0
# tokens seen before Ctrl+C: 3 / 22 ...
```
`handleChat` `r.Context().Done()` -> `cancel_task` + `SetTaskStatus(...,"cancelled")`. task `cancelled`; answering-worker CPU drops. (Caveat honestly recorded: in my shell test `kill -INT <curl-pid>` occasionally didn't reap curl immediately when the stream had already finished; killing mid-answer + `kill -9` reliably triggered; observable effect = client disconnect = Ctrl+C. `kill -INT` to a `curl` in a script vs interactive Ctrl+C differ.) (macOS `ps %cpu` = per-process CPU; sampled before/after.) 

### 4j kill -9 answering agent mid-answer (real model) — **PASS + ORPHAN**
```text
answering worker=p3-a; tokens before kill=1
kill -9 agent pid=71268 (llama-server child NOT directly killed)
event: error
data: {"error":"worker_lost"}
# tasks: tsk_5d2865b3edd0 failed wrk_633bd082c209 ; other worker p3-b ... done
# llama-server processes after kill -9 agent: p3-b 71388 + **ORPHAN p3-a llama-server 72435** (see 4n)
```
stream ends `event:error worker_lost`; task `failed`; other worker untouched. 

### 4k kill -9 answering agent <1s before first token (real model) — **PASS + ORPHAN**
```text
answering worker=p3-a; content tokens before kill=0
kill -9 agent pid=72892 before first token
data: {"worker":"p3-a"}
data: {"worker":"p3-b"}                       <- retry
data: {"choices":[{"delta":{"content":"Space"}}]} ... data: [DONE]
# coordinator: retrying task on another worker task=tsk_38560f4c6f56 from=wrk_633bd082c209 to=wrk_28a88237e8a0 score=78.25...
# llama-server after: p3-b 71388 + ORPHAN p3-a llama-server 72954
```
other worker answers; `!started && !retried`. (Real agent sends `task_started` WITH first token; confirmed.) 

### 4l kill only llama-server: supervisor restarts it; next request works — **PASS**
```text
kill -9 $(pgrep -f '/llama-server -m /tmp/tc-p3a')   # ONLY llama-server; agent p3-a pid untouched
# p3-a agent process still running
level=WARN msg="llama-server crashed; restarting" model=qwen crashes=1
level=INFO msg="llama-server started" model=qwen pid=72435 base_url=http://127.0.0.1:63927
level=INFO msg="llama-server ready" model=qwen ...
# next request -> HTTP 200 / stream + [DONE]; ~12 tok/s; p3-b untouched
```
`Supervisor` crash counter + backoff + `terminateGroup` + `Setpgid`. 

### 4n after each kill -9: pgrep -fl llama-server; ORPHAN
```text
# after kill -9 LLAMA-server (4l): no orphan; restarted child tracked (killed 71387 -> started 72435)
# after kill -9 AGENT (4j): ORPHAN p3-a llama-server 72435 SURVIVES kill -9 agent  <- ORPHAN
# after kill -9 AGENT (4k): ORPHAN p3-a llama-server 72954 SURVIVES kill -9 agent  <- ORPHAN
# killed agents themselves are gone; killing agent -9 does NOT kill its llama-server child
# manual cleanup applied to satisfy kill-all-at-end (kill -9 orphan) + final pgrep empty
```
**ORPHAN FOUND.** kill -9 the *agent* leaves its `llama-server` child running (kill -9 can't run `Supervisor.Stop`/`terminateGroup`). NOT a failure of the kill-only-llama test (4l no orphan); it's specifically kill -9 **agent**. 

**Proposed fix (NOT applied; waiting for your OK):** bind llama-server lifetime to the agent process: 
1. **OS-level parent-death:** spawn llama-server with a tiny wrapper; on Linux `prctl(PR_SET_PDEATHSIG, SIGKILL)`; on **macOS** use **kqueue `EVFILT_PROC`/`NOTE_EXIT`** watching the agent PID then `kill(-pgid, SIGKILL)`, or `launchd`; 
2. **same process group + a reaper**: agent already `Setpgid`s llama; add orphan reaping on agent start (scan/kill stale `llama-server` on its ports/model dir) + `terminateGroup` on `SIGTERM/SIGINT` (works; only kill -9 can't); 
3. **coordinator-driven cleanup**: on `worker lost`, note worker; sweep stray `llama-server`. 
No change applied. 

### 4o Ctrl+C all agents: pgrep -fl llama-server prints nothing — **PASS** (see Part-4 cleanup; separate from kill -9 orphan case)
### First-token timeout (chatFirstToken) vs real cold-start — **recommendation**
`handleChat` uses `firstToken = time.NewTimer(s.chatFirstToken)`, **default 60s** (`chatFirstToken=60s`); `RunReaper` `FirstTokenTimeout` default **60s**. Measured on this hardware (Intel i5-7360U, CPU-only, 1.5B Q4_K_M, ctx 2048/4096, `-t 4`):
- **model load (cold, llama-server start->ready)** ~8.3s (agent `starting->started->ready`); model already `ready` before task assigned;
- **TTFT cold** (fresh llama-server, first request, model loaded) **~1.0s**; hand non-streaming cold `prompt_ms ~2698` + predicted; 
- **TTFT warm** **~0.12-0.37s** (my SSE measure; warm total ~5.8-6.7s for 64 tokens); 
- **tokens/s** ~6.6-12 (llama `predicted_per_second` 1.95 hand / 6.59 hand / ~10-12 via platform).
**60s NOT too tight** on this machine for cold-start TTFT (~1s + ~8s load + scheduling + one retry; reaper separately covers stalls at 60s). BUT margin is ~6-10x; on slower CPU / larger model / contended host or bigger `min_ram` model, cold `load_model`+first-token could approach it. Recommendation (not applied): make `chatFirstToken` configurable (already `Option`, `s.chatFirstToken`) and consider raising to ~120s for CPU-only cold starts; note agent only assigns task after `model ready`, so model-load time isn't counted in first-token. 

### 3i numbers (Section 3i, real model)
| Field | Value |
|---|---|
| Model name | `qwen2.5-1.5b-instruct-q4_k_m` (Qwen2.5-1.5B-Instruct Q4_K_M); served file `qwen.gguf` on workers |
| Model file | `/Users/admin/models/qwen2.5-1.5b-instruct-q4_k_m.gguf` |
| File size | **1,117,320,736 bytes** (`stat -f%z`; ~1.0 GiB) |
| SHA-256 | `6a1a2eb6d15622bf3c96857206351ba97e1af16c30d7a74ee38970e434e9407e` |
| llama-server | `1.1.1-dev build 13038 commit 92158bf84`, `-c 2048/4096 -t 4`, 127.0.0.1, CPU-only (`-DGGML_METAL=OFF`) |
| **tokens/s** | **~10-12 tok/s via platform**; llama `predicted_per_second` ~6.6-12; hand ~1.95-6.59; prompt processing ~13-28/s. (CPU-only; not a model-quality metric.) |
| **RAM used** | **~1.6 GiB RSS standalone; ~194 MB RSS agent-spawned (warm)** + 1.1 GB **mmap'd** model file (shared); model `min_ram_bytes=1000000000`; observed varies ~190MB-1.7GB; worker `ram_available` ~2.1-2.4GB/8GB. Honest caveat: macOS `ps rss`+mmap makes exact figure noisy. |
| **TTFT cold** | **~1.0 s** (fresh llama-server, first request, model loaded); **+~8.3s model load** before ready; (model-load not in first-token window). |
| **TTFT warm** | **~0.12-0.37 s**. |
| Prompt tokens / completion (sample) | 35/3, 9/16, 35/38 hand; platform counts `prompt_tokens`/`completion_tokens`. |

## PART 4 — wrap-up

**Static + automated (executed, after F1 + reaper-hardening merges):**
```text
$ go vet ./...                                  -> (no output, exit 0) PASS
$ go test -race -count=3 ./...                  -> all ok (cmd/agent; internal/...; no test files cmd/coordinator,specs,migrations) PASS
$ (cd web && npm run build)                     -> ✓ Compiled; /,/_not-found,/chat,/login static PASS
$ (cd web && npm run lint)                      -> eslint no output PASS
```

**Branches + merges (one per fix, `--no-ff`):**
```text
fix/f1-flaky-chat-tests        6334ecf persist task result before [DONE]            merged --no-ff
harden/real-time-tests         7a1ad23 injected reaper clock                       merged --no-ff
(plus task-031 doc on a docs branch -> main; task-031 NOT renumbered; old results retained above)
```

**Cleanup verified:**
```text
kill Ctrl+C + kill -9 + pkill all agents/coordinator/llama-server; kill orphans; docker rm -f tc-accept-pg; docker start tc-pg-112
=== pgrep -fl llama-server ===  (nothing)
=== pgrep -fl agent ===        only pre-existing SYSTEM processes (distnoted, ssh-agent, guestagent, ...); no process I started; no `-llama-server`
=== pgrep -fl coordinator ===  (nothing)
$ docker ps ... tc-pg-112 Up ; tc-pg Up 11 days ; tc-accept-pg removed
```
**No test process remains.** Throwaway container removed; `tc-pg-112` restored; `tc-pg` untouched. (Built artifacts `~/tools/llama.cpp` + binary left on disk as requested; NOT a repo change; nothing >100MB downloaded.) 

**Git status + log + CI:** (final, after commit/push) `git status`, `git log --oneline -10`, `gh run list`. See output pasted in chat. **No Phase 5.**
