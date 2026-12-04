# Task 026 — Chat endpoint with SSE (Step 4.4)

## 1. Task overview

- **Task ID:** `task-026`
- **Project step:** Phase 4, Step 4.4
- **Problem being solved:** The coordinator can load a model on a worker and send it a `run_task` command, but there is no user-facing way to ask a question and see the answer. The answer arrives token by token, so a normal JSON response would hide progress until the end.
- **Goal:** Add `POST /v1/chat/completions` that validates the request, creates a task, picks a worker, sends `run_task` over the command WebSocket, and streams the worker's tokens to the HTTP client as Server-Sent Events (SSE). First event names the worker, then OpenAI-style delta chunks, then `[DONE]`. Closing the browser sends `cancel_task` and cancels the task.
- **Why necessary:** This is the first user path through the platform: question → scheduler → worker → streamed answer. Later steps add retries and the chat UI.
- **Previous task/dependency:** task-025 (partial `run_task` messages and `parseSSELine`), task-024 (tasks), task-023 (scheduler), task-021 (command channel).

## 2. Architecture and workflow

```mermaid
sequenceDiagram
    participant U as Admin/curl
    participant C as Coordinator
    participant G as Gateway
    participant A as Agent
    participant L as llama-server
    U->>C: POST /v1/chat/completions (session cookie)
    C->>C: validate body, create task queued
    C->>C: Candidates -> Pick -> assigned
    C->>G: run_task
    G-->>A: run_task
    C-->>U: 200 + SSE "worker" event
    A->>L: POST /v1/chat/completions (stream)
    L-->>A: SSE token chunks
    A-->>C: task_started + token messages
    C-->>U: data: {choices:[{delta:{content}}]}
    A-->>C: task_done
    C-->>U: data: [DONE]
    Note over U,C: browser closes -> cancel_task + task cancelled
```

## 3. Files changed

| File | Responsibility | Change |
|---|---|---|
| `internal/coordinator/chat.go` | New chat endpoint | Validation, scheduling, task creation, SSE writer, cancellation, scheduling log. |
| `internal/coordinator/streams.go` | New SSE router | `TaskStream`, `TaskStreams`, `StreamEvent`, `EnvelopeFor`. |
| `internal/coordinator/server.go` | HTTP wiring | New route, `tasks`/`streams` fields, `WithTasks`, `WithStreams`, `WithChatTimeout`, task message routing in `handleConnect`, `WorkerDisconnected` on socket close. |
| `internal/coordinator/store/task.go` | Task persistence | `SetTaskWorker`, `SetTaskResult`, `Task()` for diagnostics; made `MemoryTaskStore` concurrency-safe. |
| `internal/coordinator/store/postgres.go` | Task persistence | Matching SQL for the two new store methods. |
| `internal/coordinator/scheduler/pick.go` | Scheduling | Exported `Score` so the chat handler logs the real score. |
| `internal/agent/runtask.go` | Agent execution | `handleRunTask`, `runTask`, `cancelTask`, token relay, token estimates. |
| `internal/agent/commands.go` | Command switch | `run_task` and `cancel_task` cases, cancel-function map, `BaseURL` in supervisor interface. |
| `cmd/coordinator/main.go` | Production wiring | Task store (Postgres or memory) passed to the handler. |
| Tests (see §8) | — | `chat_test.go`, `runtask_test.go`, `commands_load_test.go`. |

## 4. Functions and methods explained

### `Server.handleChat(w, r)`

Input: an admin-authenticated JSON body `{model, messages, max_tokens}`. Output: either a JSON error or an SSE stream.

Steps: limit body to 1 MiB; validate `model`, non-empty `messages`, `0 <= max_tokens <= 4096`; look up model metadata (404 when unknown); build scheduler candidates from `reg.List()`; `Pick`; if no candidate, return 503 immediately with `{"error":"no capacity"}`; create a `queued` task; log the scheduling decision; move it to `assigned`; verify `http.Flusher`; register a `TaskStream`; send `run_task`; write SSE headers and the worker event; then consume stream events.

Nothing about message content is logged — only task id, worker, score, candidate count and token counts.

### `TaskStreams`

Maps `taskID -> TaskStream` and `workerID -> taskID`. `Deliver` routes an agent message to the right waiting HTTP request. `WorkerDisconnected` ends a stream immediately when the command socket dies. `FailTask` is used by the reaper in the next step.

`TaskStream.Send` is non-blocking: a full or closed inbox drops the event, so a slow HTTP client can never stall the WebSocket read loop.

### `CommandHandler.handleRunTask` / `runTask` (agent)

The agent refuses a `run_task` when no model is ready. Otherwise it starts a goroutine so the command read loop can still answer pings and `cancel_task`. It POSTs a streaming request to the supervisor's `BaseURL`, parses each SSE line with the existing `parseSSELine`, sends `task_started` before the first token, one `token` per delta and `task_done` with token counts at the end. Failures become `task_error`.

### `writeSSE`

Writes `event: <name>\n` (optional) plus `data: <json>\n\n` and calls `http.Flusher.Flush()` after every token. Without the flush, the HTTP stack could buffer several tokens and the UI would update in jumps.

## 5. Algorithms and logic

- **Scheduling:** `scheduler.FromViews` turns registry views into candidates; `Pick` ranks them with `Score` (low CPU, few active tasks, +50 when the model is already loaded). `Score` is exported so the log line shows the same number used for the decision.
- **Conflict-safe assignment:** `queued -> assigned` goes through `SetTaskStatus`, which is an atomic conditional update in both stores. Two concurrent requests cannot both claim the same task.
- **Streaming:** a buffered channel (256 events) decouples the WebSocket reader from the SSE writer. The chat handler selects between stream events, a first-token timer and request cancellation.
- **Cancellation:** `r.Context().Done()` triggers `cancel_task`, then `assigned|running -> cancelled`.
- **No hang on failure:** no candidate returns 503 before headers are written; a first-token timeout ends the stream with an error event.

## 6. Engineering decisions

| Decision | Why | Alternative | Trade-off |
|---|---|---|---|
| Admin session for chat auth | Real user auth is Phase 5; reuse the existing session. | Build user accounts now. | No per-user identity yet. |
| SSE over long polling | Tokens must be visible as they arrive. | Poll a task endpoint. | One HTTP connection per answer. |
| One writer per WebSocket already in Gateway | Keep ordering; never add a second writer for chat. | Write directly from the chat handler. | Commands and pings share one queue. |
| `TaskStreams` indirection | Worker messages only carry a task id; the router finds the waiting request. | Global broadcast channel. | Must clean up on every exit path. |
| Non-blocking `Send` | A slow browser must not block the command channel. | Blocking send. | Very slow clients can lose deltas. |
| Background goroutine for `run_task` | A model answer can take minutes; the read loop must stay alive. | Handle inline. | Need a cancel map for in-flight tasks. |
| Reuse `parseSSELine` | The agent already understands OpenAI-style chunks. | New parser. | Only extracts `delta.content`. |

## 7. Go concepts and patterns learned

- **`http.Flusher`:** streaming requires an explicit flush after each write.
- **SSE framing:** `data: ...\n\n`, with `[DONE]` as the sentinel and `event:` for named events.
- **Buffered channels as a queue:** the stream inbox decouples two goroutines with different speeds.
- **`select` with `context.Done()`:** one loop handles normal events, timeouts and client cancellation.
- **Dependency injection via options:** `WithTasks`, `WithStreams`, `WithChatTimeout` keep tests independent of production storage.
- **Conditional status transitions:** `SetTaskStatus(id, from, to)` is an optimistic-concurrency guard.
- **Goroutine per long operation:** `run_task` must not block the WebSocket reader.

## 8. Testing explained

All tests use `httptest`, the real Gateway with a fake `wsWriter`, and a fake llama-server — no model and no `llama-server` binary.

| Test | Proves |
|---|---|
| `TestChatSSEStreamsTokensOneByOne` | SSE headers, worker-first event, tokens flushed one by one, `[DONE]`, task done with counts. |
| `TestChatNoCapacityReturns503Immediately` | No online candidate → immediate JSON 503. |
| `TestChatClientDisconnectCancelsTask` | Browser cancel → `cancel_task` sent, task ends `cancelled`. |
| `TestChatValidationAndAuth` | 400 for bad JSON/missing messages/oversized `max_tokens`, 404 for unknown model, 401 without session. |
| `TestChatRequiresFlusher` | Handler fails clearly when `http.Flusher` is unavailable. |
| `TestStreamEventRouting` | Worker-to-stream routing and `worker_lost` on disconnect. |
| `TestAgentRunTaskRelaysTokens` | Fake llama-server tokens arrive as `task_started`, `token`, `token`, `task_done`. |
| `TestAgentRunTaskWithoutReadyModelFails` | No ready model → immediate `task_error`. |
| `TestAgentCancelTaskStopsStream` | `cancel_task` ends a slow stream with a cancelled error. |

Real output on `step-4.4-chat-sse`:

```text
$ go vet ./...
VET_OK

$ go test -race -count=3 ./...
EXIT=0
ok  	node-agent/cmd/agent	2.761s
?   	node-agent/cmd/coordinator	[no test files]
ok  	node-agent/internal/agent	9.577s
ok  	node-agent/internal/agent/runtime	13.619s
ok  	node-agent/internal/api	6.015s
ok  	node-agent/internal/coordinator	37.959s
ok  	node-agent/internal/coordinator/registry	7.398s
ok  	node-agent/internal/coordinator/scheduler	3.422s
ok  	node-agent/internal/coordinator/store	3.094s
ok  	node-agent/internal/metrics	4.606s
ok  	node-agent/internal/server	6.154s
?   	node-agent/internal/specs	[no test files]
?   	node-agent/migrations	[no test files]
```

### Manual check with a fake worker (no `llama-server` installed)

A temporary fake worker registered over HTTP, connected to the real command
WebSocket, and streamed token messages. Real `curl -N` output against a real
coordinator on `127.0.0.1:9196`:

```text
=== 503 with no worker ===
{"error":"no capacity"}

HTTP 503
=== curl -N with --max-time 2 (simulates Ctrl+C after 2s) ===
data: {"worker":"fake-host-a"}

data: {"choices":[{"delta":{"content":"tok00 "}}]}
... (tok01 … tok08)

=== scheduler log line ===
level=INFO msg="scheduling decision" task=tsk_253bf3b6656c worker=wrk_128a940f8f22 worker_name=fake-host-a score=88 candidates=1
```

The fake worker was deleted after the run. No real model or `llama-server` was
used.

## 9. Execution walkthrough

1. Admin logs in and POSTs `{"model":"tiny","messages":[{"role":"user","content":"hi"}]}`.
2. The handler validates, creates `tsk_…` as `queued`, and calls `Pick`. With one online worker and score 88, it chooses `wrk_chat`.
3. It logs `scheduling decision task=tsk_… worker=wrk_chat worker_name=chat-host score=88 candidates=1`.
4. The task becomes `assigned`; `run_task` is queued on the Gateway.
5. SSE headers are written and `data: {"worker":"chat-host"}` is flushed immediately.
6. The agent streams tokens from llama-server; every delta is flushed as an OpenAI-style `data:` frame.
7. `task_done` produces `data: [DONE]`, the task moves to `done` with token counts, and the HTTP handler returns.
8. If the browser disconnects, the handler sends `cancel_task` and marks the task `cancelled`.

## 10. Important lessons

- A streaming response must be flushed per event; buffering defeats the purpose.
- The WebSocket read loop must never block on a slow HTTP client.
- Cancellation is a protocol feature, not just a local `context.CancelFunc`: the worker must be told.
- Log scheduling metadata, never prompts or answers.
- A task store that is only touched from one goroutine is still unsafe when tests and handlers run concurrently; `MemoryTaskStore` needed a mutex.

## 11. Questions to test my understanding

1. Why is the worker event written before any token?
2. What breaks if `TaskStream.Send` blocks when the inbox is full?
3. Why does the agent run `run_task` in a goroutine?
4. How does `cancel_task` reach the worker, and what marks the task cancelled?
5. Why can a 503 be returned for "no capacity" but an error event is used after headers are sent?

## 12. Future considerations

- **Necessary now:** Step 4.5 retries a failed worker and ends streams when a worker disappears.
- **Later:** real user auth (Phase 5), accurate tokenizer counts, backpressure-aware token delivery, and per-user rate limits.
- **Unnecessary at this stage:** WebSockets for the browser response, or storing full answers.
