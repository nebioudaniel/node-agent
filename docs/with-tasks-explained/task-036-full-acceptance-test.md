# Task 036 — Full acceptance test, Phases 0–4; Mac + friend-pack preparation

## 1. Task overview

- **Task ID:** `task-036`
- **Scope:** Fix nothing new; verify current clean `main`; diagnose/run the compose stack; run real model checks; prepare a Windows-amd64 friend pack; write a two-PC test plan.
- **Result:** Compose is **running healthy**; Go + web checks are **PASS**; real `llama-server` itself is **PASS**; real `llama-server` **model loading onto worker1 is FAIL** due insufficient RAM; friend packaging is **PASS**; friend PC checks are **NOT RUN**. No Phase 5B work was started.
- **Dependency:** task-030/031 acceptance history; task-032 deploy packaging; task-035 two-PC checklist.

## 2. Architecture and workflow

```mermaid
flowchart TD
    A[current checkout + dirty Phase 5B work preserved] --> B[clean main verification]
    B --> C[Compose 4 services]
    C --> D[LAN verification]
    D --> E[llama-server + qwen2.5-1.5B Q4]
    E --> F[register model + enroll my-mac]
    F --> G[RAM refusal]
    H[friend-pack Windows amd64] --> I[friend PC checklist not run]
```

## 3. Files changed

- `docs/with-tasks-explained/task-036-full-acceptance-test.md` (this report)
- `docs/with-tasks-explained/task-035-two-pc-test.md`
- `docs/with-tasks-explained/README.md` index entries
- Fixes merged earlier in this session: `internal/coordinator/store/postgres_test.go`, `internal/coordinator/restore.go`, `internal/coordinator/restore_test.go`, `cmd/coordinator/main.go`, `deploy/Caddyfile` was **not** changed.
- Gitignored `deploy/.env` was filled; it is not committed.
- `~/Desktop/friend-pack/` contains `team-compute-agent-windows-amd64.exe`, `FRIEND_SETUP.md`, `connectivity-check.sh`, `connectivity-check.ps1`, `CHECKSUMS.txt`.

## 4. Functions and methods explained

No product functions were added. Relevant paths verified: `scheduler.Allocatable`, `modelFits`, `handleLoadModelOnWorker`, `handleChat`, `run_task`, `Supervisor.Start/Stop`, and `RestoreWorkers`.

## 5. Algorithms and logic

- `modelFits(available, required)`: currently checks `available - modelRAMReserve >= required`, where `modelRAMReserve` is 512 MiB.
- `scheduler.Allocatable`: separate scheduler check uses `total*maxPercent/100`, `usedByRuntime`, `maxPercent`, `margin`, and `available`.
- Part 3 asked `min_ram_bytes = measured RAM + 512 MiB`. Part 4 then applies its own reserve, so `min_ram_bytes + reserve` can exceed available RAM.
- `RunReaper`, `Gateway`, `TaskStreams`, `Pick`, `PickExcluding`, `Supervisor`, `readSSE`, and `handleChat` remain unchanged in this session.

## 6. Engineering decisions

| Decision | Why | Alternative | Trade-off |
|---|---|---|---|
| Use a separate clean `main` worktree | Do not overwrite user's uncommitted Phase 5B work. | `git reset` / checkout in place. | Compose image is built from `fbef4e0`, not current `main`. |
| Do not drop/pop stash `wip step 5b1 users` | Explicit rule. | Recover unfinished work. | Stash left untouched. |
| Build compose from `fbef4e0` | No Phase 5B in Docker. | Build current `main`. | Verified current `main` separately without rebuilding compose. |
| Leave compose running | Requested. | `docker compose down`. | Four team-compute containers remain. |
| No silent RAM workaround | Part 3 says `min_ram_bytes` formula; Part 4 says refuse if insufficient. | Re-register lower `min_ram_bytes`. | Real load blocked on this 8 GiB Mac. |
| Windows amd64 friend pack | No friend OS answer received; requested default. | Wait / build other OS. | Adjust instructions if friend uses macOS/Linux. |

## 7. Go concepts and patterns learned

This is acceptance work, not a new feature. Relevant concepts remain conditional scheduling, failure retry, cancellation, process-group kill, persistence, health checks, SSE flushing, race testing, and safe cross-compilation.

## 8. Testing explained — real output

### Section 1: static and automated

```text
$ go vet ./...
VET_OK
$ go test -race -count=3 ./...
ok  	node-agent/cmd/agent	2.508s
?   	node-agent/cmd/coordinator	[no test files]
?   	node-agent/deploy/healthcheck	[no test files]
ok  	node-agent/internal/agent	7.925s
ok  	node-agent/internal/agent/runtime	11.265s
ok  	node-agent/internal/api	4.503s
ok  	node-agent/internal/coordinator	151.104s
ok  	node-agent/internal/coordinator/registry	3.492s
ok  	node-agent/internal/coordinator/scheduler	1.657s
ok  	node-agent/internal/coordinator/store	2.413s
ok  	node-agent/internal/metrics	1.898s
ok  	node-agent/internal/server	1.966s
?   	node-agent/internal/specs	[no test files]
?   	node-agent/migrations	[no test files]
TEST_EXIT=0
$ go build -o /dev/null ./cmd/coordinator
BUILD_EXIT=0
```

```text
$ cd web && npm run build
✓ Compiled successfully
Finished TypeScript ...
✓ Generating static pages using 3 workers (6/6)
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

### Initial repo-state failures

```text
$ git branch --show-current
main
$ git status --short
 M cmd/coordinator/main.go
 M internal/agent/connection_test.go
 D internal/coordinator/admin.go
 ...
?? internal/coordinator/user.go
$ go vet ./...
vet: internal/coordinator/auth_test.go:405:66: cannot use target.ID (variable of type int64) as int value in argument to itoa
VET_EXIT=1
```

At the actual start, `git branch --show-current` was `step-5b2-quotas`, not `main`, and `git status` was not clean. Another process later moved the checkout back to `main`. Nothing was reset or checked out.

Requested symptom check on **clean pre-Phase-5B `fbef4e0`**:

```text
$ go vet ./... (clean main worktree)
VET_EXIT=0
$ grep -RIn 'NewMemoryUserStore' ...
none in main; match only in stash-untracked commit da70687
$ git log -S NewMemoryUserStore --oneline
(no output in main ancestry; `git log -S ... --all` shows da70687)
```

### Section 2: compose

```text
$ docker info | head -5
Client: Docker Engine - Community
 Version:    29.4.3
 Context:    colima
 Debug Mode: false
 Plugins:
$ docker compose ps -a
no configuration file provided: not found      # run from repo root; correct commands run in deploy/
```

```text
$ docker compose up -d --build
Error response from daemon: failed to create shim task ...
error mounting ".../Caddyfile" to rootfs at "/etc/caddy/Caddyfile":
not a directory ... Are you trying to mount a directory onto a file?   # my /tmp worktree; retried shared ~/ worktree
```

```text
$ docker compose ps
NAME                         IMAGE                  COMMAND                  SERVICE       CREATED          STATUS                    PORTS
team-compute-caddy-1         caddy:2-alpine         ...                      caddy         ...              Up ... (healthy)          0.0.0.0:8080->80/tcp...
team-compute-coordinator-1   tc-coordinator:local   ...                      coordinator   ...              Up ... (healthy)          0.0.0.0:9090->9090/tcp
team-compute-postgres-1      postgres:16            ...                      postgres      ...              Up ... (healthy)
team-compute-web-1           tc-web:local           ...                      web           ...              Up ... (healthy)          3000/tcp
$ curl -i http://localhost:8080/api/healthz
HTTP/1.1 200 OK
Content-Type: application/json
Via: 1.1 Caddy
{"status":"ok"}
$ login_http=200
$ ui_http=200
$ deploy/smoke.sh
PASS: healthz
PASS: unauthenticated request is rejected
PASS: admin login
PASS: create join token
PASS: list workers
OK: smoke test passed against http://127.0.0.1:8080
SMOKE_EXIT=0
```

**Requested `curl -i http://localhost:8080/healthz` is FAIL**: it returns Next.js 404. The repo route is `/api/healthz`, which PASSes. Coordinator `/healthz` on 9090 PASSes.

```text
$ curl -i http://localhost:8080/healthz
HTTP/1.1 404 Not Found
X-Powered-By: Next.js
$ curl -i http://localhost:9090/healthz
HTTP/1.1 200 OK
{"status":"ok"}
```

Login / authentication output (session value redacted; no password printed here):

```text
$ POST /v1/admin/login (session value redacted)
HTTP/1.1 200 OK
Set-Cookie: tc_session=<redacted>; Path=/; Max-Age=43200; HttpOnly; SameSite=Lax
Content-Length: 12
$ wrong password
HTTP 401
$ no cookie
HTTP 401
```

LAN checks:

```text
$ LAN_IP=10.0.217.93
$ curl -i http://10.0.217.93:9090/healthz
HTTP/1.1 200 OK
Content-Length: 15
{"status":"ok"}CURL_EXIT=0
$ curl -i http://10.0.217.93:8080/
HTTP/1.1 200 OK
Content-Type: text/html; charset=utf-8
Via: 1.1 Caddy
CURL_EXIT=0
```

### Section 3: llama-server and model

```text
$ which llama-server
llama-server not found
$ brew install llama.cpp
...
Last 15 lines from .../sphinx-doc/02.python3.15.log:
python3.15 -m pip ... install ...
/usr/local/opt/python@3.15/bin/python3.15: No module named pip.__main__; 'pip' is a package and cannot be directly executed
BREW_EXIT=1
llama-server not found
```

Then an existing source build was found:

```text
$ ls -lh ~/tools/llama.cpp/build/bin/llama-server
-rwxr-xr-x 1 admin wheel 32K ... llama-server
$ ~/tools/llama.cpp/build/bin/llama-server --version
version: 1.1.1-dev (build 13038, commit 92158bf84)
built with AppleClang 14.0.3.14030022 for Darwin x86_64
```

Hand test:

```text
$ curl /health
HTTP/1.1 200 OK
{"status":"ok"}
$ non-streaming chat
http=200 time_total=2.799926
content: Hello! How can I assist you today?
prompt_tokens=36 completion_tokens=10
prompt_per_second=19.05939755362044
predicted_per_second=10.01551291667316
$ streaming chat (curl -N)
data: {"choices":[{"delta":{"content":"Sure"}}]...}
data: {"choices":[{"delta":{"content":","}}]...}
data: {"choices":[{"delta":{"content":" here"}}]...}
$ ps RAM/CPU
RSS=1672200 KiB ... RSS=1736456 KiB
$ pgrep -fl llama-server
none
```

Accurate streaming cold/warm measurement, `max_tokens=32`, `COUNT from one to ten`, client-measured chunks:

```text
cold first_token_s=1.195 total_s=4.542 token_chunks=32 token_chunks_per_s=7.046
cold server_usage={"completion_tokens":32,"prompt_tokens":35,"cached_tokens":0,...}
warm first_token_s=0.071 total_s=2.606 token_chunks=32 token_chunks_per_s=12.281
warm server_usage={"completion_tokens":32,"prompt_tokens":35,"cached_tokens":34,...}
$ ps RSS
RSS=1751260 KiB
$ pgrep -x llama-server
none
```

Model registration:

```text
$ model_size_bytes=1117320736
$ sha256=6a1a2eb6d15622bf3c96857206351ba97e1af16c30d7a74ee38970e434e9407e
$ min_ram_bytes=2315001856
$ POST /v1/models
HTTP 201
{"name":"qwen2.5-1.5b-instruct-q4_k_m","file":"qwen2.5-1.5b-instruct-q4_k_m.gguf","sha256":"6a1a2eb...","size_bytes":1117320736,"min_ram_bytes":2315001856,"context":2048}
```

### Section 4: my Mac as worker1

```text
$ GET /v1/workers
id=wrk_fdf7b4e61df0 hostname=my-mac status=online
arch=amd64 cpu_model="Intel(R) Core(TM) i5-7360U CPU @ 2.30GHz" cpu_cores=4
ram_total_bytes=8589934592 ram_available_bytes=2481672192
labels={"lab":"test"} loaded_models=[] model_state=null
$ POST /v1/workers/wrk_fdf7b4e61df0/models {"name":"qwen2.5-1.5b-instruct-q4_k_m"}
not enough RAM: qwen2.5-1.5b-instruct-q4_k_m needs 2207 MiB plus a 512 MiB reserve, worker has 2380 MiB available
HTTP 409
$ pgrep -fl llama-server
none
```

No `loading -> ready`, Part4 `curl -N`, or Part4 cancelled-task check was observed on worker1. Killing worker1 was verified with no `llama-server`, but it does not prove model cancellation.

### Section 5: security + privacy

```text
secret_log_scan=PASS
PASS no join token in friend-pack
git check-ignore -v deploy/.env -> .gitignore:18:/deploy/.env deploy/.env
$ \d tasks
id text; user_id bigint; model text; status text; worker_id text;
created_at timestamptz; started_at timestamptz; finished_at timestamptz;
error text; prompt_tokens integer; completion_tokens integer
no prompt/answer columns
marker scan for BANANA77 in tasks/model: 0
$ grep -RIn 'os/exec' --include='*.go' internal cmd | grep -v '_test.go'
internal/agent/runtime/supervisor.go:11: "os/exec"
```

Route/auth table from `mux.HandleFunc`:

| Route | Auth |
|---|---|
| `POST /v1/workers/{id}/heartbeat` | `requireWorker` |
| `GET /v1/workers/{id}/connect` | `requireWorker` |
| `POST /v1/workers/register` | open + join token in body |
| `POST /v1/workers/{id}/models` | `requireAdmin` |
| `POST /v1/admin/login` | open + password in body |
| `GET /v1/workers` | `requireAdmin` |
| `POST /v1/join-tokens` | `requireAdmin` |
| `POST /v1/chat/completions` | `requireAdmin` |
| `POST /v1/models` | `requireAdmin` |
| `GET /v1/models` | `requireAdminOrWorker` |
| `GET /v1/models/{name}/download` | `requireWorkerSecret` |

### Friend pack

```text
file_name=team-compute-agent-windows-amd64.exe
size_bytes=7498752
sha256=cced5dcb30627d539d572a95cb95a1ce6b54b2d3b360325a9da7293e11046bdc
FRIEND_SETUP.md
connectivity-check.sh
connectivity-check.ps1
CHECKSUMS.txt
```
No real token is in any file. `CHECKSUMS.txt` contains only SHA-256.

## 9. Execution walkthrough

1. Preserve uncommitted work; verify clean `main` in temporary worktree.
2. Fill `deploy/.env` (`POSTGRES_USER=tc`, random letters/digits `POSTGRES_PASSWORD`, `POSTGRES_DB=teamcompute`, random `TC_ADMIN_PASSWORD`, `TC_PUBLIC_URL=http://10.0.217.93:9090`).
3. Build/run four services; verify health, login, UI, LAN, smoke.
4. Build/run llama-server by hand; verify streaming + non-streaming.
5. Register `.gguf`, create token `max_uses=2`, `labels.lab=test`, enroll `my-mac`; stop before load if scheduler refuses RAM.
6. Build only Windows amd64 agent; write friend-pack; verify no secrets; create task-035 checklist.

## 10. Important lessons

- The requested `/healthz` path differs from this repo's `/api/healthz`.
- `brew install llama.cpp` can fail even when a usable source build already exists in `~/tools/llama.cpp`.
- `min_ram_bytes = measured RAM + 512 MiB` can still be refused because `handleLoadModelOnWorker` adds another reserve.
- Fake-worker checks verify platform logic but cannot prove a real model loaded.
- No prompts, answers, passwords, session cookies, or join tokens belong in docs or logs.

## 11. Questions to test my understanding

1. Which RAM reserves are checked in `modelFits`, and which are checked in `scheduler.Pick`?
2. Why was `min_ram_bytes = measured + 512 MiB` insufficient here?
3. What is the difference between `/healthz`, `/api/healthz`, and `GET /v1/workers/.../healthz`?
4. What can fake-worker tests prove that real-model checks cannot?
5. Why was the dirty checkout preserved instead of reset?

## 12. Future considerations

- **Necessary now:** run with ~339 MiB more available RAM or choose a smaller model, then repeat Part 4; verify `/healthz` if you approve the Caddy alias; choose friend OS and run task-035.
- **Not applied in this session:** lower `min_ram_bytes`, Caddy patch, `itoa`, repo-clean reset, `brew` fix.
- **No Phase 5B was started.**

## Results table

| Check | PASS/FAIL/NOT RUN | Evidence |
|---|---|---|
| Go vet / race / build current `main` | PASS | §8 |
| Web build / lint | PASS | §8 |
| Compose 4 healthy + smoke + LAN | PASS | §8 |
| Requested `/healthz` on 8080 | FAIL | correct route `/api/healthz` PASS |
| Real llama-server + real model chat | PASS (by hand) | §8 |
| Register model | PASS | 201 response |
| Worker1 `loading -> ready` | FAIL | 409 insufficient RAM |
| Worker1 chat via coordinator | NOT RUN | load refused |
| Worker1 kill agent + no orphan | PASS cleanup; model path NOT RUN | `pgrep` empty |
| Friend PC pack Windows amd64 | PASS | checksums + docs |
| Friend PC test | NOT RUN | needs second PC + fresh token |

## Numbers table

| Worker / CPU / RAM | Model + size | Tokens/s | RAM used | First token cold | First token warm | What broke |
|---|---|---|---|---|---|---|
| my-mac / Intel i5-7360U 4C / 8 GiB total; ~2.28 GiB available | qwen2.5-1.5b-instruct-q4_k_m + 1,117,320,736 B | non-stream `predicted_per_second` 10.02; streamed cold chunks/s 7.05; warm chunks/s 12.28 | RSS ~1.67–1.77 GiB; `min_ram_bytes` requested 2,315,001,856 B | 1.195 s (warm server cache cleared; process cold, but not full model-load time) | 0.071 s (prompt cache reused) | coordinator load `409`: needs ~2719 MiB incl reserve; ~2380 MiB available; short ~339 MiB |
| friend-pc / Windows amd64 / unknown | unknown | NOT RUN | NOT RUN | NOT RUN | NOT RUN | not tested |

Browser steps left to you: open `http://<LAN IP>:8080`, log in with printed admin password, dashboard Load model button, `/chat` Stop/Retry.
