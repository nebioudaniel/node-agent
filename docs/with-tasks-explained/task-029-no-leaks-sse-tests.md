# Task 029 — Leak audit and SSE parser tests (Phase 4 follow-up)

## 1. Task overview

- **Task ID:** `task-029`
- **Project step:** Phase 4 follow-up (before Phase 5)
- **Problem being solved:** Two risks remained after Step 4.6. First, chat prompts and answers must never be logged or persisted — an error string coming from a worker is untrusted and could echo content. Second, `readSSE` handles chunk boundaries that no test covered, and the web project had no test runner.
- **Goal:** Grep and audit every Go log/storage site near message content, fix any leak, add log-capture tests with unique markers, add Vitest and six `readSSE` tests, then run the full Go and web gates.
- **Why necessary:** The project rule is "never store or log prompts or answers." A test suite makes that rule enforceable, and chunk-boundary tests protect streaming correctness.
- **Previous task/dependency:** task-026 (chat SSE), task-028 (chat page).

## 2. Architecture and workflow

```mermaid
flowchart TD
    A[worker task_error] --> B[chat handler]
    B --> C[SSE error frame to user: full string]
    B --> D[errorCode classifier]
    D --> E[slog: fixed category only]
    F[prompt in HTTP body] --> G[chatRequest struct]
    G --> H[run_task envelope to worker]
    H --> I[token events -> TaskStream -> SSE]
    I --> J[never logged, never stored]
    K[Response.getReader chunks] --> L[readSSE buffer]
    L --> M[events at blank lines / EOF]
```

## 3. Files changed

| File | Responsibility | Change |
|---|---|---|
| `internal/coordinator/chat.go` | Chat handler | Added `errorCode`; logs worker error categories instead of raw worker text. |
| `internal/coordinator/leak_test.go` | New audit test | Captures coordinator logs and asserts prompt/answer/error markers never appear. |
| `internal/agent/leak_test.go` | New audit test | Captures agent logs during `run_task` and asserts prompt/answer markers never appear. |
| `web/src/lib/stream.test.ts` | New tests | Six chunk-boundary and frame-shape tests for `readSSE`. |
| `web/package.json`, `web/package-lock.json` | Tooling | Installed `vitest` and its `vite` peer; added `npm test`. |
| This document | Explanation | Audit results and real outputs. |

## 4. Functions and methods explained

### `errorCode(reason string)`

Maps a worker-supplied error string to a fixed category: `worker_lost`, `cancelled`, `timeout`, `no_model`, `no_capacity`, or `worker_error`. The chat handler still sends the original string to the browser in an `event: error` frame — the user should see what happened — but only the category is logged. This closes the only path where arbitrary worker text could enter the log.

### `TestChatDoesNotLogPromptOrAnswer`

Installs a `slog.TextHandler` writing to a mutex-protected buffer as the default logger, runs a real chat request through `httptest`, delivers an answer token containing a unique marker, waits for the `task done` log, then asserts neither the prompt marker nor the answer marker appears in the buffer.

### `TestChatDoesNotLogWorkerErrorContent`

Delivers a `task_error` whose text contains a unique marker. The marker must appear in the SSE frame (the client still gets the detail) but not in logs; the log must contain `reason=worker_error`.

### `readSSE` tests

Use `new ReadableStream` + `TextEncoder` to build `Response` objects with controlled chunks, then collect events with `for await` and compare them with `toEqual`.

## 5. Algorithms and logic

- **Log classification:** a small `strings.Contains` switch. It is intentionally coarse: safety comes from discarding arbitrary text, not from trying to guess which part is a prompt.
- **Log capture:** `slog.SetDefault` with a locked buffer; restored with `t.Cleanup`. The mutex prevents a race between the HTTP handler goroutine and the test assertion.
- **Chunk reconstruction:** `readSSE` appends each decoded chunk to `buffer`, emits complete lines at `\n`, and flushes the decoder plus a pending event at EOF. The tests cover every boundary where this could fail.

## 6. Engineering decisions

| Decision | Why | Alternative | Trade-off |
|---|---|---|---|
| Log an error category, not the worker string | A worker could echo prompt/answer text in an error. | Log raw reason. | Less detail in operator logs; the user still sees the full SSE error. |
| Keep full error in the SSE response | The user needs an actionable message. | Return only the category. | None for privacy: the response goes to the same user who sent the prompt. |
| No global logger injection into `Server` | A one-line `slog.SetDefault` in the test is enough; changing production constructors for tests is unnecessary. | Add `WithLogger` option. | Tests must not call `t.Parallel`. |
| Install Vitest + Vite | No test runner existed, and Vitest requires Vite at runtime. | Hand-test only. | Two dev dependencies (~27 packages) added. |
| Keep `readSSE` parser hand-written | It is ~100 lines and already used in production. | Switch to an SSE library. | Tests now pin its behaviour. |

## 7. Go concepts and patterns learned

- **`slog.SetDefault` / `TextHandler`:** logs can be redirected to a buffer for assertions.
- **Mutex-protected test buffer:** even a `bytes.Buffer` needs a lock when a server goroutine writes while the test reads.
- **Untrusted error strings:** an error from another process is data, not a safe log message.
- **`strings.Contains` category switch:** a simple allow-list-style classifier.
- **Async generators in TypeScript:** `for await` over `readSSE` makes streaming code look like iteration; tests use the same pattern.

## 8. Testing explained

### Leak audit — real grep output

```text
$ grep -RInE '(slog|log)\.[A-Za-z]+\(.*(message|messages|content|text|delta|prompt|answer|body)' --include='*.go' internal cmd
internal/coordinator/server.go:404: s.log.Warn("invalid worker message", "worker", id, "err", err)
internal/coordinator/server.go:415: s.log.Warn("model_state message without payload", "worker", id)
internal/coordinator/server.go:428: s.log.Warn("unknown worker message ignored", "worker", id, "type", env.Type)
internal/agent/commands.go:152: h.log.Warn("rejected run_task", "err", "missing task id, model or messages")
```

Conclusions for each hit and the other content-bearing sites:

| Hit | Conclusion |
|---|---|
| `server.go:404` invalid worker message | `err` comes from `json.Unmarshal`; Go's syntax errors do not include the decoded data. No content logged. |
| `server.go:415` model_state without payload | Logs only the worker id. No content. |
| `server.go:428` unknown message type | Logs only `env.Type`. No content. |
| `commands.go:152` rejected `run_task` | Static validation error text. No content. |
| `chat.go` scheduling/task logs | Log task id, worker name, score, candidate count and token counts. No content. |
| `chat.go` `task failed` | **Gap found:** logged `ev.Error` verbatim. Fixed with `errorCode`. |
| `runtask.go` error logs | HTTP client errors and scanner errors; neither includes request or response bodies. |
| `streams.go` `StreamEvent.Text` | Holds one token in an in-memory channel for SSE delivery. Necessary transient transport, not logged or persisted. |
| `api.RunTask.Messages` / `api.Token.Text` | Wire structs for `run_task` and token relay; never written to a store or log. |
| `store.Task` / SQL | Persist model name, status, worker, timestamps, token counts and failure category — no messages or answers. |

### New tests

| Test | Proves |
|---|---|
| `TestChatDoesNotLogPromptOrAnswer` | A unique prompt marker and answer marker never appear in coordinator logs. |
| `TestChatDoesNotLogWorkerErrorContent` | Worker error text reaches the client but is classified before logging. |
| `TestErrorCodeCategories` | The six categories map correctly. |
| `TestAgentRunTaskDoesNotLogPromptOrAnswer` | A successful `run_task` produces no agent log at all. |
| `readSSE` (6 tests) | Split events, split `data:` line, split UTF-8, final chunk without blank line, `event: error`, `[DONE]`. |

Real output:

```text
$ go vet ./...
VET_OK

$ go test -race -count=3 ./...
GO_TEST_EXIT=0
ok  	node-agent/cmd/agent	2.205s
?   	node-agent/cmd/coordinator	[no test files]
ok  	node-agent/internal/agent	8.788s
ok  	node-agent/internal/agent/runtime	9.166s
ok  	node-agent/internal/api	3.373s
ok  	node-agent/internal/coordinator	21.549s
ok  	node-agent/internal/coordinator/registry	3.848s
ok  	node-agent/internal/coordinator/scheduler	1.655s
ok  	node-agent/internal/coordinator/store	1.914s
ok  	node-agent/internal/metrics	2.569s
ok  	node-agent/internal/server	2.604s

$ npm install -D vitest
added 18 packages ...
$ npm install -D vite        # vitest's peer dependency
added 9 packages ...

$ npm test
TEST_EXIT=0
 RUN  v5.1.2 /Users/admin/Desktop/node-agent/web
 Test Files  1 passed (1)
      Tests  6 passed (6)

$ npm run build
BUILD_EXIT=0
Route (app)
┌ ○ /
├ ○ /_not-found
├ ○ /chat
└ ○ /login

$ npm run lint
LINT_EXIT=0
```

## 9. Execution walkthrough

1. A chat request with prompt marker `PROMPT_MARKER_8842a1` is sent to the coordinator.
2. The coordinator logs only `scheduling decision` (task id, worker, score, candidates).
3. The fake worker sends a token containing `ANSWER_MARKER_5521de`; it goes through `TaskStream` to SSE and is never logged.
4. In the error case, the worker sends an error containing `ERROR_MARKER_1c77aa`. The user sees it in `event: error`; the log says only `reason=worker_error`.
5. The agent side logs nothing when `run_task` succeeds.
6. In the web tests, controlled byte chunks are fed to `readSSE`; six assertions confirm the parser reconstructs lines and UTF-8 correctly.

## 10. Important lessons

- Treat an error string from another process as untrusted data.
- A privacy rule is only as strong as the test that pins it; unique markers make leakage obvious.
- Streaming parsers fail at boundaries, so test the boundaries explicitly.
- Sometimes a "smallest test runner" still needs a peer dependency; report exactly what was installed.

## 11. Questions to test my understanding

1. Why is the full worker error safe in the SSE response but not in the log?
2. Why does the log-capture test need a mutex-protected buffer?
3. Which `readSSE` test would fail if the final `decoder.decode()` flush were removed?
4. Why did installing Vitest also install Vite?
5. Is `StreamEvent.Text` a leak? Why or why not?

## 12. Future considerations

- **Necessary now:** Phase 5 user authentication; keep the no-content logging rule there too.
- **Later:** structured audit logs with a field allow-list, and more `readSSE` cases (comments, multiple `data:` lines).
- **Unnecessary at this stage:** a logging framework, or persisting full answers for history.
