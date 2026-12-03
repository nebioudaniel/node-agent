# Task 021 — WebSocket Command Channel (Step 3.4)

## 1. Task overview

- **Task ID:** `task-021`
- **Project step:** Phase 3, Step 3.4
- **Problem being solved:** Heartbeats are agent → coordinator only. The
  coordinator needs a way to push work to an agent without polling, and the
  agent needs to survive coordinator restarts. A raw WebSocket is a good fit,
  but it also introduces a new attack surface: every message must be treated as
  untrusted input.
- **Goal:**
  - `GET /v1/workers/{id}/connect` upgrades to a WebSocket after the same
    worker auth used by heartbeats (404 before 401).
  - The agent keeps the channel open forever, reconnecting with `Backoff`.
  - A typed `Envelope` carries `load_model`, `unload_model`, `ping`, `drain`
    from the coordinator and `model_state`, `pong`, `going_away` from the agent.
  - The coordinator gateway keeps one connection per worker, one writer
    goroutine per connection, and replaces an old connection on reconnect.
  - The agent has a fixed command switch. Unknown types are logged and ignored.
    There is no `exec` command and never will be.
  - Message size and read/write time are bounded.
- **Why it is necessary in the overall project:** Step 3.5 sends `load_model`
  through this channel. Without it, the coordinator would have no way to tell a
  worker to start serving a model.
- **Previous task or dependency:** task-020 (runtime supervisor).

## 2. Architecture and workflow

```mermaid
sequenceDiagram
    participant A as Agent
    participant C as Coordinator
    A->>C: GET /v1/workers/{id}/connect (Bearer secret)
    C->>C: requireWorker: 404 unknown, 401 bad secret
    C-->>A: 101 Switching Protocols
    C->>C: gateway.Attach(id, conn)
    C-->>A: ping (every 30s)
    A-->>C: pong
    C-->>A: load_model {name,url,sha256,size}
    A-->>C: model_state {name,state,error}
    Note over C: coordinator restarts
    C--xA: socket closed
    A->>C: reconnect with Backoff
```

The HTTP server still owns heartbeats. The WebSocket is a second, long-lived
HTTP request. `http.Server.Shutdown` does not close hijacked connections, so
the coordinator explicitly calls `Gateway.CloseAll()` on shutdown; otherwise an
agent would keep talking to a dead process until a TCP timeout.

## 3. Files changed

| File | Responsibility | What changed |
|---|---|---|
| `internal/api/messages.go` | Wire format | `Envelope`, `LoadModel`, `UnloadModel`, `ModelState`, message and state constants. |
| `internal/coordinator/gateway.go` | Connection registry | `Gateway`, `Attach`, `Detach`, `Send`, `Connected`, `CloseAll`, `MarkPong`, `LastPong`, one writer loop per connection, ping ticker. |
| `internal/coordinator/server.go` | HTTP route | `GET /v1/workers/{id}/connect`, `handleConnect`, gateway field, `NewHandlerWithGateway`. |
| `internal/coordinator/registry/registry.go` | State storage | `Worker.ModelState`, `View.ModelState`, `SetModelState`. |
| `internal/agent/commands.go` | Command switch | `CommandHandler`, `Handle`, field validation, `SetSender`, ping/pong, drain, going-away, unknown-type handling. |
| `internal/agent/connection.go` | Client channel | `RunCommands`, `connectOnce`, `commandURL`, reconnect/backoff, read/write timeouts, read limit, `going_away`. |
| `internal/agent/client.go` | Identity access | `idMu`, `identity()`, `setIdentity()` so heartbeat and command loops share identity safely. |
| `cmd/agent/main.go` | Wiring | Starts `RunCommands` next to `Run`. |
| `cmd/coordinator/main.go` | Wiring | Creates the gateway, passes it to the handler, closes it on shutdown. |
| `go.mod`, `go.sum` | Dependency | `github.com/coder/websocket`. |

## 4. Functions and methods explained

### `api.Envelope`

```go
type Envelope struct {
    Type        string       `json:"type"`
    LoadModel   *LoadModel   `json:"load_model,omitempty"`
    UnloadModel *UnloadModel `json:"unload_model,omitempty"`
    ModelState  *ModelState  `json:"model_state,omitempty"`
}
```

One envelope shape in both directions keeps logging and decoding simple. The
`Type` field selects which payload is meaningful; a payload for a different
type is ignored. `ModelState.Error` is only set on failure.

### `Gateway.Send(workerID, msg)`

Marshals the envelope, finds the current connection, and enqueues the bytes on
a buffered channel. Returns `ErrNotConnected` if there is no live connection.
If the buffer is full, the connection is dropped and the same error is
returned: a worker that cannot keep up reconnects and resyncs instead of
growing coordinator memory without bound.

### `Gateway.Attach` / `Detach` / `CloseAll`

- `Attach` installs the new connection, closes any previous one for the same
  worker, and starts exactly one writer goroutine.
- `Detach` removes a connection only if it is still the current one. This
  matters when an old read loop finishes after a reconnect: it must not delete
  the replacement.
- `CloseAll` closes every connection and is called on coordinator shutdown.

### `Gateway.writeLoop`

The only goroutine that calls `Write`. It selects on the send channel, a ping
ticker (30 s), and a done channel. WebSocket permits only one concurrent
writer, so serialising here is required, not optional.

### `handleConnect`

Upgrades the request, sets the 1 MiB read limit, attaches the connection, and
reads until the socket fails. It handles `pong` (records liveness), `going_away`
(logs), and `model_state` (stores in the registry). Unknown message types are
logged and ignored.

### `CommandHandler.Handle(ctx, env)`

A fixed switch over the allowed types:

- `ping` → reply `pong`.
- `drain` → log that the agent should stop accepting new work.
- `going_away` → log that the coordinator is restarting.
- `load_model` → validate every field, then start the load (Step 3.5).
- `unload_model` → validate the name, then stop the model (Step 3.5).
- anything else → log and ignore.

There is no dynamic dispatch table and no `exec` case.

### `validateLoadModel`

Checks:

- name is a bare, shell-safe identifier (no `/`, `\`, `..`, spaces, or shell
  punctuation; at most 128 characters),
- `size >= 0`,
- `sha256` is exactly 64 hex characters,
- URL scheme is `http` or `https`,
- URL host and scheme match the configured coordinator,
- URL path starts with `/v1/models/`.

The last two checks stop a compromised or buggy coordinator from making the
agent download from an arbitrary host or hit an unrelated coordinator endpoint.

### `Client.RunCommands`

Loads the identity (from memory or `identity.json`), then loops:

1. Dial `ws(s)://…/v1/workers/{id}/connect` with the Bearer secret.
2. Install a sender on the handler.
3. Read commands until the socket fails.
4. Log the disconnect and reconnect with `Backoff` (100 ms base, 5 s cap).

It never exits because the coordinator is down. On context cancellation it
sends `going_away` and closes with a normal WebSocket close handshake.

## 5. Algorithms and logic

### Reconnect loop

```text
attempt = 0
loop:
  if no identity: wait 200ms; continue
  connected = dial
  attempt++
  if connected: attempt = 1
  delay = Backoff(attempt)
  log("disconnected; reconnecting", delay)
  sleep(delay) or exit on ctx.Done
```

A successful dial resets the budget so a long-lived channel that dies once does
not inherit a huge delay. If the coordinator is down for a while, the delay
grows exponentially up to 5 s.

### One-writer rule

`Gateway.Send` never writes to the socket. It only enqueues. `writeLoop` is the
single writer, so pings and commands cannot interleave bytes. `CloseNow` is
called from `Detach`/`CloseAll`; `coder/websocket` makes close safe against an
in-flight write, and the write timeout bounds the wait.

### Read/write bounds

- Coordinator and agent read limit: 1 MiB.
- Coordinator write timeout: 10 s.
- Agent write timeout: 10 s.
- Coordinator read timeout: 90 s, refreshed by a 30 s ping; a dead peer is
  detected without waiting forever.
- Agent read timeout: 90 s, so an idle or half-open socket reconnects.

## 6. Engineering decisions

| Decision | Why we chose it | Alternative | Trade-off |
|---|---|---|---|
| One writer goroutine per connection | WebSocket forbids concurrent writers. | Mutex around `Write`. | One goroutine and a channel per worker. |
| Replace old connection on reconnect | A reconnect should take over immediately. | Reject the second connection. | The old read loop must tolerate being detached. |
| Drop slow consumers | Bounded memory and a self-healing reconnect. | Block `Send` or grow the buffer. | A slow worker may miss a command and resync. |
| Close gateway connections on shutdown | Hijacked sockets are not closed by `Server.Shutdown`. | Rely on TCP timeouts. | Coordinator must remember to call `CloseAll`. |
| Fixed switch, no `exec` | A remote command channel is a security boundary. | Generic command registry. | New message types require a code change. |
| Validate URL host/path on the agent | Never trust a coordinator-supplied URL blindly. | Download any URL. | Slightly more validation code. |
| 1 MiB message limit | Commands are tiny; large frames are a DoS vector. | Unlimited frames. | A future large payload needs a different transport. |
| `going_away` on shutdown | The coordinator can distinguish a planned restart. | Silent close. | Best-effort only. |

## 7. Go concepts and patterns learned

- **`coder/websocket`:** `Accept`, `Dial`, `Read`, `Write`, `Close`,
  `CloseNow`, `SetReadLimit`, `StatusGoingAway`.
- **Hijacked connections:** they are outside `http.Server`'s normal connection
  tracking, so shutdown needs explicit cleanup.
- **One-writer pattern:** a channel plus a dedicated goroutine instead of a
  mutex around the socket.
- **Interface for testability:** `wsWriter` lets the gateway tests use a fake
  connection with no network.
- **`context.WithTimeout` per read/write:** bounds a hung peer without closing
  the whole loop on every message.
- **Mutex-protected identity:** the heartbeat and command goroutines now share
  `Client.id` safely.
- **Fixed switch as an allow-list:** unknown input is ignored, not dispatched.

## 8. Testing explained

No real model and no real `llama-server` are needed. The coordinator tests use
`httptest` and the real `coder/websocket` client; the agent reconnect test runs
the real coordinator handler on a real listener.

| Test | Proves |
|---|---|
| `TestGatewaySendUnknownWorker` | `Send` returns `ErrNotConnected`. |
| `TestGatewayReplacesConnection` | A second `Attach` closes the first and sends go to the second. |
| `TestGatewayDetachDoesNotRemoveReplacement` | An old read loop cannot delete the new connection. |
| `TestGatewayCloseAll` | Shutdown closes every connection and clears the map. |
| `TestWebSocketPingPong` | Real dial, ping, pong, and a second ping on the same socket. |
| `TestWebSocketUnknownTypeDoesNotKillConnection` | An unknown frame is ignored; the socket stays usable. |
| `TestWebSocketStoresModelState` | `model_state` reaches `registry.View.ModelState`. |
| `TestWebSocketUnknownWorkerIs404Before401` | Unknown worker → 404; known worker without secret → 401. |
| `TestWebSocketReconnectReplacesOldConnection` | A new connection closes the old one and receives commands. |
| `TestCommandHandlerPingRepliesPong` | Ping produces exactly one pong. |
| `TestCommandHandlerUnknownTypeIsIgnored` | `exec` and unknown types are ignored; ping still works. |
| `TestCommandHandlerRejectsBadLoadModel` | A URL for another host produces `model_state failed`. |
| `TestValidateLoadModel` | Name, size, SHA-256, scheme, host, and path validation. |
| `TestValidModelName` | Allowed and rejected name shapes. |
| `TestCommandURL` | `http`→`ws`, `https`→`wss`, base path preserved. |
| `TestRunCommandsReconnectsAfterCoordinatorRestart` | Real coordinator stops, a new one binds the same port, the agent reconnects and answers a ping. |

### Commands and real results

```text
$ go vet ./...
VET_EXIT=0

$ go test -race -count=3 ./...
ok  	node-agent/cmd/agent	2.850s
?   	node-agent/cmd/coordinator	[no test files]
ok  	node-agent/internal/agent	8.486s
ok  	node-agent/internal/agent/runtime	13.859s
ok  	node-agent/internal/api	6.455s
ok  	node-agent/internal/coordinator	34.864s
ok  	node-agent/internal/coordinator/registry	7.471s
ok  	node-agent/internal/coordinator/store	4.887s
ok  	node-agent/internal/metrics	2.723s
ok  	node-agent/internal/server	3.229s
?   	node-agent/internal/specs	[no test files]
?   	node-agent/migrations	[no test files]
TEST_EXIT=0
```

### Manual restart check (real processes, PostgreSQL-backed coordinator)

The coordinator and agent ran as real binaries on `127.0.0.1:9194` and
`127.0.0.1:8194`. The coordinator used `tc-pg-112` so the worker record
survived the restart. The ping/pong path was exercised by the real WebSocket
test, then the coordinator was stopped for 10 seconds and restarted on the same
port.

```text
=== worker before restart ===
id=wrk_df8d13a6b1dd status=online seq=1 last_seen=2026-12-03T14:03:04.498736+03:00 model_state=None
=== stopping coordinator ===
=== sleeping 10s with coordinator down ===
=== restarting coordinator on the same port ===
=== worker after restart (seq must have advanced) ===
id=wrk_df8d13a6b1dd status=online seq=4 last_seen=2026-12-03T14:03:22.475817+03:00 model_state=None
```

```text
=== coordinator log: persistence + channel ===
level=INFO msg="loaded persisted workers" count=0
level=INFO msg="worker command channel connected" worker=wrk_df8d13a6b1dd
level=INFO msg="worker command channel closed" worker=wrk_df8d13a6b1dd err="failed to get reader: use of closed network connection"
level=INFO msg="worker command channel disconnected" worker=wrk_df8d13a6b1dd
level=INFO msg="loaded persisted workers" count=1
level=INFO msg="worker command channel connected" worker=wrk_df8d13a6b1dd
```

```text
=== agent log: disconnect, reconnect, heartbeat failures ===
level=INFO msg="command channel connected" worker=wrk_df8d13a6b1dd url=ws://127.0.0.1:9194/v1/workers/wrk_df8d13a6b1dd/connect
level=WARN msg="command channel disconnected; reconnecting" ... err="failed to get reader: failed to read frame header: EOF" backoff=142.414071ms
level=WARN msg="command channel disconnected; reconnecting" ... err="... connection refused" backoff=267.772036ms
level=WARN msg="command channel disconnected; reconnecting" ... err="... connection refused" backoff=708.455397ms
level=WARN msg="command channel disconnected; reconnecting" ... err="... connection refused" backoff=1.277935398s
level=WARN msg="command channel disconnected; reconnecting" ... err="... connection refused" backoff=2.355690154s
level=WARN msg="heartbeat failed" err="... connection refused"
level=WARN msg="command channel disconnected; reconnecting" ... err="... connection refused" backoff=4.700945548s
level=WARN msg="command channel disconnected; reconnecting" ... err="... connection refused" backoff=2.597651468s
level=WARN msg="heartbeat failed" err="... connection refused"
level=INFO msg="command channel connected" worker=wrk_df8d13a6b1dd url=ws://127.0.0.1:9194/v1/workers/wrk_df8d13a6b1dd/connect
```

`seq` advanced from 1 to 4 across the outage, so heartbeats resumed rather than
the agent restarting from zero.

## 9. Execution walkthrough

1. The agent registers and saves its identity.
2. `RunCommands` dials `ws://coordinator/v1/workers/wrk_…/connect` with
   `Authorization: Bearer <secret>`.
3. `requireWorker` returns 404 for an unknown id before checking the secret,
   then 401 for a bad secret.
4. `websocket.Accept` upgrades, sets the read limit, and `Gateway.Attach`
   installs the connection and starts its writer.
5. The coordinator sends `ping` every 30 s; the agent replies `pong`.
6. Step 3.5 will send `load_model`; the agent validates it, downloads, verifies,
   starts the supervisor, and reports `model_state`.
7. On coordinator shutdown, `Gateway.CloseAll` closes the socket. The agent logs
   the disconnect and reconnects with backoff. Heartbeats continue throughout.

## 10. Important lessons

- A WebSocket is a second protocol on top of HTTP; auth must run before the
  upgrade, not after.
- Hijacked connections need explicit shutdown handling.
- One writer per connection is a protocol requirement, not a style choice.
- Reconnect logic must replace, not accumulate, connections.
- A remote command channel should have a closed message set and no generic
  execution primitive.
- Validate URLs on the receiving side; a trusted service can still be buggy.

## 11. Questions to test my understanding

1. Why does `requireWorker` check 404 before 401, and why does that matter for
   a WebSocket route?
2. What breaks if `Gateway.Send` writes directly to the socket instead of
   enqueueing?
3. Why does `Detach` compare the connection pointer before deleting it?
4. Why is `CloseAll` necessary if `http.Server.Shutdown` already stops the
   server?
5. Why must the agent validate the download URL host even though the
   coordinator is trusted?

## 12. Future considerations

- **Necessary now:** Step 3.5 sends `load_model` through `Gateway.Send`.
- **Later:** authentication of individual command payloads (signatures), a
  per-worker command queue with acknowledgements, metrics for reconnect counts,
  and a dashboard indicator for command-channel health.
- **Unnecessary at this stage:** a message broker, protobuf, or a second
  transport. One WebSocket per worker is enough for the fleet size.
