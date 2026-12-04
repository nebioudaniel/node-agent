# Task 027 — Failure handling (Step 4.5)

## 1. Task overview

- **Task ID:** `task-027`
- **Project step:** Phase 4, Step 4.5
- **Problem being solved:** A worker can die or error while answering a chat request. If that happens before any token is shown, the user should get an answer from another worker. If it happens after tokens have been shown, retrying would duplicate visible text, so the stream must end with a clear error. A stalled task must also be ended by the reaper instead of hanging the browser forever.
- **Goal:** Retry once on another worker before the first token; emit `event: error` with `{"error":"worker_lost"}` mid-answer; end streams on reaper timeouts and worker socket disconnects; prove the next request after a worker reconnect succeeds.
- **Why necessary:** Without this, one bad worker could hang or corrupt a chat response, and a dead agent would leave HTTP requests open until a long timeout.
- **Previous task/dependency:** task-026 (SSE chat endpoint), task-024 (tasks and reaper).

## 2. Architecture and workflow

```mermaid
flowchart TD
    A[run_task sent] --> B{First token seen?}
    B -- no --> C[error or worker_lost]
    C --> D{PickExcluding failed worker finds another?}
    D -- yes --> E[SetTaskWorker + resend run_task + new worker event]
    D -- no --> F[SSE event: error, task failed]
    B -- yes --> G[worker_lost / error]
    G --> H[SSE event: error, task failed, no retry]
    I[Reaper timeout] --> J[OnTimeout -> streams.FailTask]
    K[WebSocket read loop exits] --> L[Fail running tasks + WorkerDisconnected]
```

## 3. Files changed

| File | Responsibility | Change |
|---|---|---|
| `internal/coordinator/chat.go` | Chat handler | `retryOn` closure, retry-before-first-token, no retry after tokens, error data kept readable. |
| `internal/coordinator/streams.go` | Already present | Used by the reaper callback and disconnect path (no change in this step). |
| `internal/coordinator/server.go` | WebSocket read loop | On disconnect: fail running tasks and end the active stream immediately. |
| `internal/coordinator/reaper.go` | Timeout sweeper | `OnTimeout` callback so a failed task ends its SSE stream. |
| `cmd/coordinator/main.go` | Wiring | Starts the reaper with a callback into `TaskStreams`. |
| `internal/coordinator/store/task.go` | Task store | `FailRunningTasksOfWorker` so a disconnect only fails tasks that were already running. |
| `internal/coordinator/store/postgres.go` | Task store | Matching SQL update for running tasks. |
| Tests (see §8) | — | `failures_test.go`, `chat_test.go`. |

## 4. Functions and methods explained

### `retryOn(failed string)` (inside `Server.handleChat`)

Uses `scheduler.PickExcluding(cands, model, {failed:true})` to find a different online worker with capacity. It then updates the task's worker with `SetTaskWorker`, moves the `TaskStream` mapping to the new worker, resends `run_task`, logs the retry decision (task id, from, to, score, candidates) and returns the new worker id. The chat handler writes a second `{"worker":...}` event so the UI can update who is answering.

### Error branch in `handleChat`

`if !started && !retried` allows exactly one retry. Once `started` is true, the handler writes an `event: error` frame, marks the task failed and returns. `worker_lost` is treated like any other pre-token failure (retry once) but never retried after tokens.

### `RunReaper` callback

The reaper still only knows about the task store. After a conditional `running|assigned -> failed` transition succeeds, it calls `OnTimeout(taskID, reason)`. Production wires this to `streams.FailTask`, which delivers an error event to the waiting HTTP handler.

### `Server.handleConnect` defer

When a worker's WebSocket read loop exits, the coordinator detaches the connection, fails that worker's **running** tasks with `worker_lost`, and ends its active stream. Assigned tasks are left alone because the chat handler may retry them.

### `FailRunningTasksOfWorker`

A conditional bulk update: only tasks with `status = running` for that worker become `failed`. Implemented in memory and Postgres.

## 5. Algorithms and logic

- **One retry, excluding the failure:** `PickExcluding` skips the failed id and still enforces status, capacity and RAM rules. No loop: a second failure ends the request.
- **Visibility-aware failure:** the `started` flag records whether any token was already flushed to the browser. Retrying after that would show one answer followed by another, so it is forbidden.
- **Immediate disconnect handling:** the socket read loop is the earliest place the coordinator learns an agent is gone. Failing there is faster than waiting for the 45-second offline status or the reaper interval.
- **Timeout path:** reaper transitions the task first, then notifies the stream, so the persisted status and the HTTP response agree.

## 6. Engineering decisions

| Decision | Why | Alternative | Trade-off |
|---|---|---|---|
| Retry only before the first token | Avoid duplicating visible output. | Retry anytime. | A late failure ends the answer early. |
| Exactly one retry | Bounds latency and load. | Retry until success. | Two dead workers produce an error. |
| Send a second worker event on retry | The UI must stop crediting the failed worker. | Keep the first name. | Client must handle two worker events. |
| Fail only `running` tasks on disconnect | Assigned tasks may be retried; failing them would block a valid transition. | Call `FailTasksOfWorker`. | Assigned tasks rely on the chat handler to fail them. |
| Reaper callback instead of importing HTTP into the reaper | Keeps the sweeper testable and single-purpose. | Give reaper a `*Server`. | One extra callback field. |
| Error data `{"error":"worker_lost"}` | Machine-readable and readable in the UI. | Plain text. | Client must parse JSON. |

## 7. Go concepts and patterns learned

- **Closure over request state:** `retryOn` captures candidates, task id and stream so the retry logic stays in one place.
- **Conditional state transitions:** `SetTaskWorker` only updates an assigned task; the retry cannot overwrite a finished task.
- **Callback injection:** `ReaperConfig.OnTimeout` keeps the periodic job independent of HTTP handlers.
- **Deferred cleanup with meaning:** the WebSocket `defer` is where disconnect side effects belong, because every exit path passes through it.
- **Error classification:** the same `error` event is used for a worker-reported error and a lost socket; the pre-token flag decides whether to retry.

## 8. Testing explained

All tests use fake workers on the real Gateway; no `llama-server` or model is needed.

| Test | Proves |
|---|---|
| `TestChatRetriesBeforeFirstToken` | First worker errors, second worker receives the same task id and answers; task ends `done` on the second worker. |
| `TestChatWorkerLostMidAnswerEndsStream` | After a token, `worker_lost` produces `event: error` / `{"error":"worker_lost"}`, no retry, task `failed`. |
| `TestChatBothWorkersDeadEndsWithError` | Retry exhausted → clean error event and failed task. |
| `TestChatReaperTimeoutEndsStream` | Real `RunReaper` marks an assigned task failed and its callback ends the stream with a timeout error. |
| `TestChatNextRequestSucceedsAfterWorkerReconnect` | After a completed answer and a reconnect, the next request gets a new task id and succeeds. |
| `TestFailRunningTasksOfWorkerLeavesAssignedTasks` | Disconnect fails running tasks but leaves assigned tasks retryable. |

Real output on `step-4.5-failures`:

```text
$ go vet ./...
VET_OK

$ go test -race -count=3 ./...
EXIT=0
ok  	node-agent/cmd/agent	2.750s
?   	node-agent/cmd/coordinator	[no test files]
ok  	node-agent/internal/agent	8.991s
ok  	node-agent/internal/agent/runtime	11.158s
ok  	node-agent/internal/api	4.570s
ok  	node-agent/internal/coordinator	34.905s
ok  	node-agent/internal/coordinator/registry	5.959s
ok  	node-agent/internal/coordinator/scheduler	2.434s
ok  	node-agent/internal/coordinator/store	2.457s
ok  	node-agent/internal/metrics	3.529s
ok  	node-agent/internal/server	4.519s
```

### Manual checks with fake workers (no `llama-server` installed)

Three real experiments used the real coordinator and temporary fake agents;
nothing was verified against a real llama-server.

```text
=== EXP1: kill -9 answering agent mid-answer ===
data: {"worker":"exp1-a"}
data: {"choices":[{"delta":{"content":"tok00 "}}]}
... (tok01 … tok04)
event: error
data: {"error":"worker_lost"}
level=WARN msg="task failed" task=tsk_d0644f0fb6c5 worker=wrk_5ccfdf645371 reason=worker_lost

=== EXP2: worker dies before first token -> retry on other worker ===
data: {"worker":"EXP2-first"}
data: {"worker":"EXP2-second"}
data: {"choices":[{"delta":{"content":"tok00 "}}]}
level=INFO msg="retrying task on another worker" task=tsk_732daf0c4d62 from=wrk_c23719f505b3 to=wrk_bd0f0683fd89 score=70 candidates=2

=== EXP3: llama-server-only failure simulated before first token ===
data: {"worker":"EXP3-first"}
data: {"worker":"EXP3-second"}
data: {"choices":[{"delta":{"content":"tok00 "}}]}
level=INFO msg="retrying task on another worker" task=tsk_16ff584f9ba8 from=wrk_ea2f3f46c4ed to=wrk_29b4fb7719b5 score=70 candidates=2
```

EXP3 is a fake simulation: the agent sent `task_error` with "llama-server
exited" rather than actually killing a llama-server process.

## 9. Execution walkthrough

1. Two online workers with `tiny` loaded exist; the first has the better score.
2. A chat request sends `run_task` to worker one and immediately streams `{"worker":"chat-host"}`.
3. Worker one reports `task_error` before any token. The handler calls `PickExcluding({worker1})`, picks worker two, updates the task, resends `run_task` and writes `{"worker":"second-host"}`.
4. Worker two streams tokens and `task_done`; the coordinator writes `[DONE]` and stores token counts.
5. In a different request, worker one fails after a token was flushed. No retry happens: the coordinator writes `event: error` with `{"error":"worker_lost"}` and marks the task failed.
6. If the reaper sees an assigned task with no first token for too long, it marks the task failed and `OnTimeout` ends the SSE stream with a timeout error.

## 10. Important lessons

- Retries are safe only before the client has seen output.
- A disconnect is an event, not just an absence of heartbeats; acting on it early improves UX.
- Keep periodic jobs ignorant of HTTP: a callback is enough to bridge them.
- Persisted task state and the stream response must end in the same state.
- "Fail running tasks" and "retry assigned tasks" are different policies for different lifecycle phases.

## 11. Questions to test my understanding

1. Why does a mid-answer failure never retry?
2. What would go wrong if the disconnect handler failed assigned tasks too?
3. Why does the reaper use a callback instead of writing SSE itself?
4. How does `PickExcluding` avoid choosing the failed worker again?
5. Why is a second worker event sent after a retry?

## 12. Future considerations

- **Necessary now:** Step 4.6 exposes these errors in the chat page with a Retry button.
- **Later:** retry policies configurable per model, per-user cancellation, and metrics for retry counts.
- **Unnecessary at this stage:** a message queue for answers or a second transport.
