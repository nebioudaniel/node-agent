# Task 035 — Two-PC test plan (my Mac + friend's PC)

## 1. Task overview

- **Task ID:** `task-035`
- **Project step:** Phase 4/Phase 5A verification plan; **not** Phase 5B.
- **Problem being solved:** One worker cannot prove scheduling, retry, orphan checks, or multi-worker capacity across machines.
- **Goal:** Give a copy-paste checklist for a second worker on a friend's PC, plus a results table. The friend's part must not run until the operator supplies a fresh join token.
- **Dependencies:** Compose stack running; model registered; two `llama-server` binaries installed (one per PC); shared `.gguf` model available through the coordinator; Step 4.5 streams working.

## 2. Architecture and workflow

```mermaid
flowchart TD
    A[Coordinator on my Mac] --> B[Worker 1 my-mac]
    A --> C[Worker 2 friend-pc]
    B --> D[llama-server + loaded model]
    C --> E[llama-server + loaded model]
    F[Admin chat] --> A
```

## 3. Files changed

Only this document. No product code was changed. Friend packaging lives in `~/Desktop/friend-pack/`, not in the repo. No token is written into any file.

## 4. Functions and methods explained

No functions were added. Relevant existing paths: `scheduler.Pick`, `scheduler.PickExcluding`, `Gateway.Send`, `CommandHandler.runLoad`, `Supervisor.Start/Stop`, `Server.handleChat`, and `TaskStreams.WorkerDisconnected`.

## 5. Algorithms and logic

The checklist exercises:

- two workers reporting `LoadedModels`, CPU, RAM and `Allocatable`;
- scheduling selection by score and loaded-model bonus;
- `PickExcluding` retry when one worker dies before first token;
- `worker_lost` when a worker dies mid-answer;
- `Supervisor` restart when only llama-server dies;
- cancellation propagation when a client closes `curl -N`;
- process cleanup checks `pgrep -fl llama-server`, `pgrep -x llama-server`, `Get-Process llama-server`.

## 6. Engineering decisions

| Decision | Why | Alternative | Trade-off |
|---|---|---|---|
| Friend pack uses placeholders | No real token may be in any file. | Put token in commands. | Operator must paste it once. |
| Windows amd64 default | No friend OS answer was received. | Keep blocking. | Adjust asset/commands if friend uses macOS or Linux. |
| No friend run in this session | Requires a second physical PC. | Simulate with fake worker. | Real two-PC proof is left for you. |
| Results table separate | Record measurements per machine, not only pass/fail. | Only checklist. | Takes a few minutes per worker. |

## 7. Go concepts and patterns learned

This is an acceptance checklist, not new code. Relevant patterns are worker fan-out, single active run per task, conditional retry before first token, no retry after output, process-group kill, restart backoff, cancellation propagation, and orphan reaping.

## 8. Testing explained

### Preconditions

```powershell
# On my Mac (shell)
curl -i http://10.0.217.93:9090/healthz

# Friend PC connectivity first
.\connectivity-check.ps1
# or: Invoke-WebRequest http://10.0.217.93:9090/healthz -UseBasicParsing
```

### Create a fresh token (my Mac; printed once here, not saved in any file)

```bash
ADMIN_PW=$(python3 - <<'PY'
for line in open('deploy/.env'):
    if line.startswith('TC_ADMIN_PASSWORD='):
        print(line.strip().split('=',1)[1]); break
PY
)
JAR=$(mktemp)
curl -s -o /dev/null -c "$JAR" -H 'Content-Type: application/json' \
  -d "{\"password\":\"$ADMIN_PW\"}" \
  http://127.0.0.1:9090/v1/admin/login
curl -s -b "$JAR" -H 'Content-Type: application/json' \
  -d '{"ttl_seconds":3600,"max_uses":2,"labels":{"lab":"test","two_pc":"true"}}' \
  http://127.0.0.1:9090/v1/join-tokens
# Send the returned token privately to your friend. Do not commit it.
```

### Worker 1 (my Mac)

```bash
/tmp/tc-me-agent -coordinator http://10.0.217.93:9090 -token <token> \
  -name my-mac -data-dir /tmp/tc-me \
  -llama-server ~/tools/llama.cpp/build/bin/llama-server
```

Adjust the binary path if `make dist` or another installer produced it. `DYLD_LIBRARY_PATH` may be needed for a source-built macOS `llama-server`.

### Worker 2 (friend PC, Windows amd64 from `friend-pack/`)

```powershell
.\team-compute-agent-windows-amd64.exe `
  -coordinator http://10.0.217.93:9090 `
  -token <token> `
  -name friend-pc `
  -data-dir "$env:LOCALAPPDATA\team-compute-agent" `
  -llama-server "C:\tools\llama.cpp\llama-server.exe" `
  -listen 127.0.0.1:8181 `
  -models-dir "$env:LOCALAPPDATA\team-compute-agent\models"
```

### Load on both

```bash
JAR=$(mktemp); ADMIN_PW=...   # login as in preconditions
MODEL=qwen2.5-1.5b-instruct-q4_k_m
IDS=$(curl -s -b "$JAR" http://127.0.0.1:9090/v1/workers | python3 -c 'import sys,json
for w in json.load(sys.stdin):
    if w["status"]=="online" and w["hostname"] in ("my-mac","friend-pc"):
        print(w["id"],w["hostname"])')
echo "$IDS"
# For each worker id:
# curl -b "$JAR" -H 'Content-Type: application/json' -d '{"name":"'"$MODEL"'"}' \
#   http://127.0.0.1:9090/v1/workers/<id>/models
```

Check `GET /v1/workers`: `model_state` should pass `loading` → `ready`, `last.loaded_models` contains the model, and `status` is `online`. Confirm `pgrep -fl llama-server` on my Mac and `Get-Process llama-server` on friend PC show one process per worker. Confirm listeners are `127.0.0.1`, not `0.0.0.0`, for llama-server on both machines.

### Chat

```bash
curl -sN -b "$JAR" -H 'Content-Type: application/json' \
  -d '{"model":"qwen2.5-1.5b-instruct-q4_k_m","messages":[{"role":"user","content":"Say hello."}],"max_tokens":32}' \
  http://127.0.0.1:9090/v1/chat/completions
```

Required: first SSE event `{"worker":"<name>"}`; ordered token chunks; `data: [DONE]`. Repeat warm. `answered by <worker name>` on `/chat` must name whichever worker was chosen. CPU/RAM in the workers table should reflect machine load.

### Stop

Send `Ctrl+C` to `curl -N`, or click Stop on `/chat`. Task must become `cancelled`, `cancel_task` must reach the assigned worker, and worker CPU must drop. Confirm `[DONE]`/error was not incorrectly recorded as `done`.

### Failure experiments

#### kill -9 the answering agent mid-answer

1. Start a long answer; wait until at least one token has been shown.
2. Identify `"worker":"<name>"`.
3. On that machine kill only the agent process (`kill -9 <agent-pid>` or `Stop-Process -Name team-compute-agent-windows-amd64 -Force`).
4. Expect `event: error`, `data: {"error":"worker_lost"}`; task `failed`; no retry; other worker untouched.
5. Run orphan check immediately.

#### kill -9 the agent within a second, before first token

1. Stop any in-flight answer. Start a new long request.
2. Kill the answering agent process with `kill -9` before the first token or SSE `worker` + token output confirms output.
3. Expect the other online worker to receive the same task id and answer; client sees delay. Expect `retrying task on another worker`, `from`, `to`, `score`, `candidates`. If none, expect clean error/503 per headers. Other worker untouched.
4. Run orphan check.

#### kill only llama-server

1. With a healthy answering worker, kill only `llama-server`, not the agent.
   macOS/Linux: `kill -9 <llama-server-pid>`. Windows: `Stop-Process -Name llama-server -Force`.
2. Observe `Supervisor` restart attempts (up to its max crashes) and `LoadedModels` disappear while not ready.
3. Ask the next request only after `model_state=ready` again, or test exactly what happens during restart if measuring failure. Current contract for a request while not ready is `task_error`, not silent fallback to local inference.
4. Requirement wording says supervisor restarts it and next request works; record actual output. Run orphan check afterwards.

#### close the tab

Use `/chat`, start a long answer, close the tab before `[DONE]`. Task must not remain `running`; client disconnect sends `cancel_task`. Open a new tab; workers remain online; next request can schedule. Check no `llama-server` orphan remains after Ctrl+C all agents.

### Orphan check (every kill experiment + end)

macOS/Linux:

```bash
pgrep -fl llama-server || echo none
pgrep -x llama-server || echo none
ps -axo pid,command | grep '[l]lama-server'
```

Windows:

```powershell
Get-Process llama-server -ErrorAction SilentlyContinue
Get-Process llama-server -ErrorAction SilentlyContinue | Stop-Process -Force  # only after verifying
```

Report PIDs, machine, which agent died, task id, task status, and whether `llama-server` was orphaned.

## 9. Execution walkthrough

1. Bring up Compose; verify `/api/healthz`, login, UI, `deploy/smoke.sh`.
2. Register `.gguf` with correct SHA-256, size, `min_ram_bytes`, context.
3. Create `max_uses=2` join token `lab=test`; send token privately.
4. Start `my-mac`; verify online; load model; run one `curl -N`.
5. Start `friend-pc`; verify online; load model; run one `curl -N`.
6. Run scheduling, Stop, failure, cancellation and orphan checks on both.
7. Collect results per worker; clean up; kill every test process except the compose stack if it was meant to remain.

## 10. Important lessons

- A one-worker run cannot prove `PickExcluding`, retry, `worker_lost`, or no orphans on a second process tree.
- `kill -9` an agent and killing only `llama-server` are different experiments.
- Before-first-token and mid-answer kills must have different expectations.
- Always verify process cleanup on **both** PCs after every experiment.
- No prompts/answers, passwords, or tokens go into docs or logs.

## 11. Questions to test my understanding

1. Why is `worker_lost` mid-answer not retried?
2. Why is `kill -9` before first token retried on another worker?
3. What is the difference between killing `llama-server` and killing the agent?
4. How do you prove no `llama-server` orphan remains?
5. Which state proves a model is ready on both workers?

## 12. Future considerations

- **Necessary now:** execute this on two PCs and fill results.
- **Later:** reconnect-restore in-flight tasks, benchmark matrix, Windows service packaging.
- **Unnecessary at this stage:** Phase 5B or any new scheduling feature.

## Results table

| Worker / OS / CPU / RAM | Model + size | Tokens/s | RAM used | First token cold | First token warm | What broke |
|---|---|---|---|---|---|---|
| my-mac / darwin amd64 / ... / ... | qwen2.5-1.5b-instruct-q4_k_m + 1,117,320,736 B |  |  |  |  | real load currently FAIL: insufficient RAM |
| friend-pc / Windows amd64 / ... / ... | same or chosen `.gguf` + size | NOT RUN | NOT RUN | NOT RUN | NOT RUN | friend PC not tested |

Where results go: paste raw outputs into `docs/with-tasks-explained/task-NNN-two-pc-test-results.md` or an external test log; never put tokens/passwords/prompts-answers into docs or logs. Proposed fixes are listed separately, not applied.
