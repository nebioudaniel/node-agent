# Task 028 — Chat page (Step 4.6)

## 1. Task overview

- **Task ID:** `task-028`
- **Project step:** Phase 4, Step 4.6
- **Problem being solved:** The coordinator can stream an answer, but a user has no interface to ask a question. The browser also has to parse SSE frames that can split across arbitrary network chunks.
- **Goal:** Add `readSSE`, a `/chat` page with a model dropdown, prompt input, streaming answer, Stop button, `answered by <worker>` line, readable 503/error messages with Retry, and a Chat link from the dashboard.
- **Why necessary:** This is the visible result of Steps 4.4 and 4.5. Without it, the SSE endpoint is only usable from `curl`.
- **Previous task/dependency:** task-026 (SSE endpoint), task-027 (failure handling), task-015 (dashboard).

## 2. Architecture and workflow

```mermaid
flowchart TD
    A[Chat page] --> B[getModels -> dropdown]
    A --> C[streamChat POST with AbortController]
    C --> D{response ok?}
    D -- 503 --> E[Show no-capacity message + Retry]
    D -- yes --> F[readSSE over response.body.getReader()]
    F --> G[worker event -> show answered by]
    F --> H[delta content -> append token]
    F --> I[[DONE] -> finish]
    F --> J[event: error -> show error + Retry]
    K[Stop] --> L[AbortController.abort -> server sends cancel_task]
```

## 3. Files changed

| File | Responsibility | Change |
|---|---|---|
| `web/src/lib/stream.ts` | New SSE parser | `readSSE(res)` async generator handling split lines, multiple events per chunk, comments, final partial chunk. |
| `web/src/lib/api.ts` | Browser API helpers | `ChatRequest` type and `streamChat(req, signal)`, plus 401 redirect reuse. |
| `web/src/app/chat/page.tsx` | New chat page | Model dropdown, message input, streaming answer, Stop, worker line, error/Retry UI. |
| `web/src/app/page.tsx` | Dashboard | Chat navigation link in the header. |

## 4. Functions and methods explained

### `readSSE(res)`

An `AsyncGenerator<SSEEvent>` using `response.body.getReader()` and `TextDecoder`.

- `buffer` holds text after the last newline, so a line split across two network chunks is reconstructed correctly.
- `data:` lines accumulate in `dataLines`; `event:` sets the event name; `:` comments are ignored.
- A blank line dispatches one event. Multiple `data:` lines are joined with `\n`.
- After the stream ends, the decoder is flushed, a final line without a newline is consumed, and any pending event is dispatched.
- `reader.releaseLock()` runs in `finally`, even if the consumer aborts.

### `streamChat(req, signal)`

POSTs JSON to `/api/v1/chat/completions` through the Next.js rewrite, forwards an `AbortSignal` so Stop cancels the HTTP request, and redirects to `/login` on 401. It does **not** throw on 503: the page reads the JSON body to show "no capacity".

### `ChatPage.send(promptOverride?)`

Creates a new turn, sends only the current prompt (the backend owns the conversation for this step), then iterates `readSSE`:

- `data: {"worker":"..."}` → records the worker name.
- OpenAI-style `choices[0].delta.content` → appends to the answer.
- `data: [DONE]` → finishes.
- `event: error` → shows a readable message (special-casing `worker_lost`) with Retry.
- An aborted request shows "Stopped by you."

`Retry` calls `send(turn.prompt)`, creating a fresh turn.

## 5. Algorithms and logic

- **Incremental SSE framing:** scan `buffer` for `\n` after every `read()`. This is the standard way to handle chunk boundaries without assuming one chunk equals one line.
- **State per turn:** each answer is a `Turn` object; appending tokens via immutable state updates keeps React rendering predictable.
- **Abort propagation:** `AbortController.signal` reaches `fetch`, which closes the HTTP request; the coordinator then sends `cancel_task`.
- **Error classification by status and event:** 503 is handled before reading the stream; `event: error` is handled inside it.

## 6. Engineering decisions

| Decision | Why | Alternative | Trade-off |
|---|---|---|---|
| Hand-written SSE parser | No test framework or data-fetching library is installed; one small generator is enough. | Add SWR/EventSource. | Must handle chunk boundaries ourselves. |
| Keep the buffer local to the generator | One stream per request; no shared state to coordinate. | Global parser. | A cancelled generator discards its buffer. |
| Client-side answer accumulation | Tokens should appear immediately; no need to re-fetch. | Poll a task endpoint. | Reloading the page loses the answer. |
| Retry creates a new turn | Simple history model; old error stays visible. | Mutate the failed turn. | The log grows. |
| Stop uses `AbortController` | Cancels the real HTTP request, which triggers `cancel_task` server-side. | Local flag only. | A slow server may take a moment to react. |
| No unit test setup added | Build and lint already cover syntax/types; a new test runner would be a bigger dependency change. | Add Vitest. | Chunk-boundary correctness is verified by hand instructions below. |

## 7. Go concepts and patterns learned

There is no Go code in this step. The relevant front-end concepts are:

- **Async generators / `for await`:** consume a stream as it arrives rather than buffering it all.
- **`ReadableStream.getReader()`:** the browser primitive behind `fetch` response bodies.
- **`TextDecoder` with `{ stream: true }`:** required so a multi-byte character split across chunks is decoded correctly.
- **`AbortController`:** a cancellation signal shared by the UI and `fetch`.
- **Immutable React state updates:** map over turns to append text or set an error.

## 8. Testing explained

No unit test was added: `web/package.json` has only `dev`, `build`, `start`, `lint`, so there is no existing test setup. Adding one would be out of scope for this step. The parser is instead verified by the production build (TypeScript) and by this hand check:

1. Start the coordinator and a worker, log in at `/login`, open `/chat`.
2. Pick a model and send a message; tokens should appear one by one, not all at once.
3. The line under the answer should become `answered by <hostname>`.
4. Click Stop mid-answer: the answer stops growing and shows "Stopped by you."
5. With no online worker, send a message: it should show "No capacity right now…" and a Retry button.

Real commands and output on `step-4.6-chat-page`:

```text
$ npm run build
BUILD_EXIT=0
▲ Next.js 16.4.6 (Turbopack)
✓ Running next.config.ts took 154ms
- Cache Components enabled
- Partial Prefetching enabled
✓ Compiled successfully in 5.0s
  Running TypeScript ...
  Finished TypeScript in 9.7s ...
✓ Generating static pages using 3 workers (6/6) in 1398ms
Route (app)
┌ ○ /
├ ○ /_not-found
├ ○ /chat
└ ○ /login

$ npm run lint
LINT_EXIT=0
> web@0.1.0 lint
> eslint
```

## 9. Execution walkthrough

1. The page mounts and loads `/api/v1/models` into the dropdown.
2. The user types a prompt and clicks Send. A "Streaming…" turn appears.
3. `streamChat` POSTs to `/api/v1/chat/completions` with the abort signal.
4. The first SSE event names the worker; the UI shows `answered by chat-host`.
5. Each delta is appended to the answer as it is flushed.
6. `[DONE]` clears the pending marker. On 503 or `event: error`, a readable message and Retry are shown instead.
7. Clicking Stop aborts the fetch; the coordinator receives the closed request, sends `cancel_task` and marks the task cancelled.

## 10. Important lessons

- SSE is line-based, but HTTP chunks are not: keep a buffer.
- A multi-byte character can be split across chunks; `TextDecoder` must stream.
- Cancellation must travel all the way to the worker, not just stop local rendering.
- Error UX depends on distinguishing "no capacity before the stream" from "worker lost after tokens".
- A tiny purpose-built parser is easier to reason about than a new dependency for one endpoint.

## 11. Questions to test my understanding

1. Why does `readSSE` keep a `buffer` instead of parsing each `read()` value independently?
2. What happens if a `data:` line is split between two chunks?
3. Why does Stop use an `AbortController` instead of only hiding the pending marker?
4. How is 503 different from `event: error` from the user's point of view?
5. Why does Retry create a new turn instead of editing the failed one?

## 12. Future considerations

- **Necessary now:** manual browser verification by the user; Go-side checks remain green.
- **Later:** a real test runner for chunk-boundary tests, multi-turn conversation history, Markdown rendering of answers, and per-user sessions.
- **Unnecessary at this stage:** a client-side tokenizer, streaming cancellation UI animations, or a second chat transport.
