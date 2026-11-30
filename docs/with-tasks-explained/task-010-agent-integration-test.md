# Task 010 — Three-Agent HTTP Integration Test

## 1. Task overview

- **Task ID:** `task-010`
- **Project step:** Step 1.11
- **Problem:** Unit tests covered each package separately, but no test proved that
  real `agent.Client` instances, the real coordinator HTTP handler, the token
  store, and the registry work together over HTTP with time-based status.
- **Goal:** Start three real clients against an `httptest.NewServer`, let them
  register with one multi-use join token, stop one client, jump a shared fake
  clock forward, and prove the remaining clients recover to `online` while the
  stopped client becomes `offline`.
- **Why it matters:** This is the first end-to-end check of the heartbeat
  contract. It catches integration mistakes that isolated tests miss, such as
  wrong JSON keys, missing authorization, or a heartbeat interval that never
  adopts the coordinator's hint.
- **Dependency:** Step 1.10 added join-token enforcement. This test consumes a
  real token with `max_uses=3`.

## 2. Architecture and workflow

```mermaid
sequenceDiagram
    participant T as Test
    participant C1 as agent.Client #1
    participant C2 as agent.Client #2
    participant C3 as agent.Client #3
    participant H as coordinator handler
    participant R as registry (fake clock)
    participant K as TokenStore

    T->>K: Create(ttl=1h, max_uses=3)
    C1->>H: POST /v1/workers/register (token)
    C2->>H: POST /v1/workers/register (token)
    C3->>H: POST /v1/workers/register (token)
    H->>K: Consume(token) x3
    H->>R: Register worker + labels
    loop every 50ms
        C1->>H: heartbeat
        C2->>H: heartbeat
        C3->>H: heartbeat
        H->>R: RecordHeartbeat (fake now)
    end
    T->>R: List -> all three online
    T->>C2: cancel context
    T->>R: clock.Advance(50s)
    loop until a and c restamp
        C1->>H: heartbeat (new time)
        C3->>H: heartbeat (new time)
    end
    T->>R: List -> a online, c online, b offline
```

The test lives in `package coordinator`, so it can see the unexported
`fakeClock` defined in `tokens_test.go` and inject the same clock into both the
registry and the token store.

## 3. Files changed

| File | Responsibility | What changed |
|---|---|---|
| `internal/coordinator/integration_test.go` | End-to-end HTTP integration test | New file. `poll`, `byHostname`, `TestThreeAgentHeartbeatIntegration`. |
| `internal/agent/client.go` | Agent heartbeat loop | Added `SetHeartbeatInterval`, the minimal exported test hook. |
| `docs/with-tasks-explained/task-010-agent-integration-test.md` | Explanation | This document. |
| `docs/with-tasks-explained/README.md` | Documentation index | Added task 010. |

## 4. Functions and methods explained

### `poll(t *testing.T, timeout time.Duration, ok func() bool)`

Retries `ok` every 20ms until it returns true or the timeout expires, then calls
`t.Fatalf`. It does not sleep for a fixed amount of time; it waits for a
condition. The timeout is a failure bound, not a synchronisation delay.

### `byHostname(workers []*registry.View) map[string]*registry.View`

Indexes `GET`-equivalent registry views by hostname. Each test client uses a
distinct hostname (`agent-a`, `agent-b`, `agent-c`), so the test can identify
workers without reading `agent.Client`'s unexported `id` field.

### `(*agent.Client).SetHeartbeatInterval(d time.Duration)`

Sets the delayed heartbeat interval. It exists because the field is unexported
and the integration test runs in a different package. It is deliberately tiny
and intended for tests; production keeps the 5s default. Non-positive values are
ignored. It must be called before `Run`, because `Run` itself may later adopt a
shorter interval from the coordinator's `next_heartbeat_seconds` hint.

### `TestThreeAgentHeartbeatIntegration`

1. Creates a race-safe fake clock at a fixed instant.
2. Creates a registry and token store that share that clock.
3. Creates one `max_uses=3` token with a label.
4. Starts an `httptest.NewServer` around the real `NewHandler`.
5. Creates three clients, each with its own `t.TempDir()`, and sets a 50ms
   heartbeat interval.
6. Runs each client in a goroutine with its own context.
7. Polls until all three appear online.
8. Records each worker ID and the LastSeen of `agent-a` and `agent-c`.
9. Cancels only `agent-b` and waits on its done channel.
10. Advances the fake clock by 50s (past the 45s offline threshold).
11. Polls until `agent-a` and `agent-c` are online with a newer LastSeen.
12. Asserts `agent-b` is offline, and that all three worker IDs are unchanged.

## 5. Algorithms and logic

The test is event-driven rather than sleep-driven:

```text
poll(condition):
    deadline = now + timeout
    every 20ms:
        if condition() -> success
        if now > deadline -> fail
```

Why 50 seconds? The registry defines `OfflineAfter = 45s`. Advancing 50s makes
every old LastSeen offline immediately. Agents `a` and `c` then heartbeat within
50ms and restamp LastSeen at the new clock value, so they return online.

Why wait for `agent-b`'s goroutine before advancing? If its HTTP request were
still in flight, the coordinator could record a heartbeat at the new time after
the clock jump, incorrectly keeping it online. Waiting on the done channel
removes that race.

Complexity: the test is O(1) in data size; runtime is bounded by a few heartbeat
intervals and is about 120ms locally.

## 6. Engineering decisions

| Decision | Why we chose it | Alternative | Trade-off |
|---|---|---|---|
| Real `agent.Client` + real handler | Tests the actual wire contract | Mock both sides | Slower and more moving parts, but catches real integration bugs |
| `httptest.NewServer` | Uses real HTTP, not direct method calls | Call handler with `ServeHTTP` only | A real listener and goroutines, but exercises the full stack |
| Shared fake clock | Makes a 50s status transition instant and deterministic | Real 50s wait | Requires the clock to be race-safe |
| `SetHeartbeatInterval` method | Minimal exported hook; no new constructor or options plumbing | Functional option / exported field | Adds one test-only method to the client API |
| Poll instead of sleep | Waits only as long as needed and fails with a clear timeout | Fixed `time.Sleep` | Slightly more code per condition |
| Distinct hostnames | Stable identity mapping without touching unexported client state | Read identity files | Hostnames are test data and must stay unique |
| Separate `t.TempDir()` per client | Prevents identity files from colliding | One shared dir | Three small temp directories |

## 7. Go concepts and patterns learned

- **Integration test:** unlike a unit test, it starts real components and checks
  their contract.
- **`httptest.NewServer`:** provides a real URL and listener; `defer`/`Cleanup`
  closes it.
- **Context cancellation:** one client is stopped without stopping the others.
- **Goroutine lifecycle:** a done channel proves `Run` returned before the test
  changes shared time.
- **Race-safe fake clock:** a `sync.Mutex` around the time value lets the test
  goroutine advance time while HTTP handlers read it under `-race`.
- **Polling helper:** a small higher-order function (`ok func() bool`) used by
  several conditions.
- **Test hook design:** export the smallest thing needed instead of making the
  whole field public.

No formal design pattern is used here; it is a straightforward integration
harness.

## 8. Testing explained

The test proves:

- three clients can register with one token that has three uses;
- HTTP registration and heartbeat routes are wired correctly;
- heartbeats stamp LastSeen with the coordinator's injected clock;
- `agent-b` stops heartbeating and becomes offline after 50s;
- `agent-a` and `agent-c` keep heartbeating and restamp at the new time;
- worker IDs do not change, so the surviving clients did not re-register;
- no data races between the fake clock, handlers, and client goroutines.

Edge cases covered: cancellation of one client, a clock jump larger than the
offline threshold, and multiple clients using the same token concurrently.

Commands and actual results:

```text
$ go vet ./...
$ echo "VET_EXIT=$?"
VET_EXIT=0
```

```text
$ go test -race -count=10 ./internal/coordinator -run TestThreeAgentHeartbeatIntegration -v
=== RUN   TestThreeAgentHeartbeatIntegration
--- PASS: TestThreeAgentHeartbeatIntegration (0.12s)
=== RUN   TestThreeAgentHeartbeatIntegration
--- PASS: TestThreeAgentHeartbeatIntegration (0.12s)
=== RUN   TestThreeAgentHeartbeatIntegration
--- PASS: TestThreeAgentHeartbeatIntegration (0.12s)
=== RUN   TestThreeAgentHeartbeatIntegration
--- PASS: TestThreeAgentHeartbeatIntegration (0.13s)
=== RUN   TestThreeAgentHeartbeatIntegration
--- PASS: TestThreeAgentHeartbeatIntegration (0.12s)
=== RUN   TestThreeAgentHeartbeatIntegration
--- PASS: TestThreeAgentHeartbeatIntegration (0.12s)
=== RUN   TestThreeAgentHeartbeatIntegration
--- PASS: TestThreeAgentHeartbeatIntegration (0.12s)
=== RUN   TestThreeAgentHeartbeatIntegration
--- PASS: TestThreeAgentHeartbeatIntegration (0.12s)
=== RUN   TestThreeAgentHeartbeatIntegration
--- PASS: TestThreeAgentHeartbeatIntegration (0.12s)
=== RUN   TestThreeAgentHeartbeatIntegration
--- PASS: TestThreeAgentHeartbeatIntegration (0.12s)
PASS
ok  	node-agent/internal/coordinator	2.967s
```

```text
$ go test -race -count=3 ./...
ok  	node-agent/cmd/agent	1.980s
?   	node-agent/cmd/coordinator	[no test files]
ok  	node-agent/internal/agent	7.447s
ok  	node-agent/internal/api	2.273s
ok  	node-agent/internal/coordinator	6.217s
ok  	node-agent/internal/coordinator/registry	4.858s
ok  	node-agent/internal/server	3.876s
?   	node-agent/internal/specs	[no test files]
```

## 9. Execution walkthrough

1. The fake clock starts at `2026-11-30 12:00:00 UTC`.
2. Client `agent-a` registers; its LastSeen is stamped at fake time T.
3. Clients `agent-b` and `agent-c` also register with the same token; the token
   store's `Used` reaches 3 and further uses would fail.
4. Every 50ms each client sends a heartbeat. The coordinator stamps LastSeen
   with fake time T (the clock has not moved).
5. The test polls the registry until all three statuses are `online`.
6. The test cancels `agent-b`'s context. Its `Run` loop sees `ctx.Done()` and
   returns; its done channel closes.
7. The test advances the fake clock to T+50s. Reading the registry would now
   show `agent-b` offline because its LastSeen is 50s old.
8. `agent-a` and `agent-c` send their next heartbeat; LastSeen becomes T+50s.
9. The test polls until both are online again and LastSeen is newer than before.
10. The final list shows `agent-a` online, `agent-c` online, `agent-b` offline,
    with the same three IDs as before the jump.

## 10. Important lessons

- Test the contract, not just the pieces.
- Time-based systems become testable when the clock is injected.
- Do not use `time.Sleep` to guess when a background loop has done something;
  poll for the observable result.
- Wait for a cancelled goroutine to finish before changing state it might still
  write.
- A tiny test hook is better than exporting internal fields.
- `-race` is essential when a fake clock is shared across HTTP handlers and
  test goroutines.

## 11. Questions to test my understanding

1. Why does the test wait for `agent-b`'s done channel before advancing the
   clock, and what flake could happen without that wait?
2. Why is 50 seconds chosen instead of 45 seconds?
3. Why does the test use distinct hostnames rather than reading the worker ID
   from `agent.Client`?
4. Why does `SetHeartbeatInterval` have to be called before `Run`?
5. What would the poll helper report if `agent-a` never sent a heartbeat after
   the clock jump?

## 12. Future considerations

- **Necessary now:** keep this as the primary end-to-end test for heartbeat
  behavior.
- **Potential later:** run the same flow against PostgreSQL in Step 1.12 and
  assert survival across a coordinator restart; add a registration-count
  assertion to prove no re-registration explicitly.
- **Unnecessary complexity now:** a full multi-process test harness, real
  network namespaces, or load testing. Three in-process clients cover the
  contract for Phase 1.
