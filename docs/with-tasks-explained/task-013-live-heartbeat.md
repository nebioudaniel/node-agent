# Task 013 — Live Heartbeat Numbers (Step 2.2)

## 1. Task overview

- **Task ID:** `task-013`
- **Project step:** Step 2.2
- **Problem being solved:** Even with a working sampler, the agent client still
  built every heartbeat with `CPUPercent=0` and
  `RAMAvailableBytes=RAMTotalBytes`. The coordinator received placeholder data.
- **Goal:** Build each heartbeat from `sampler.Latest()`, start the sampler in
  `cmd/agent/main.go` with the root context, include it in the shutdown wait,
  clamp `RAMAvailableBytes` to `RAMTotalBytes`, and keep an injectable sampler
  seam so client tests stay deterministic.
- **Why it is necessary in the overall project:** This is the point where the
  worker list starts showing real machine state. The scheduler in a later phase
  will use exactly these numbers.
- **Previous task or dependency:** task-012 (metrics sampler); task-007 (agent
  client heartbeat loop).

## 2. Architecture and workflow

```mermaid
flowchart TD
    Main[cmd/agent run] -->|root ctx| Sampler[Sampler.Run every 2s]
    Main -->|same root ctx| Client[Client.Run]
    Client -->|wait interval| Snap[latestSnapshot]
    Snap -->|sampler set| Latest[Sampler.Latest]
    Snap -->|sampler nil| Fallback[specs placeholder]
    Latest --> Clamp[clamp available <= total]
    Fallback --> Clamp
    Clamp --> HB[api.Heartbeat]
    HB --> POST[POST /v1/workers/id/heartbeat]
    POST --> Validate[Heartbeat.Validate]
    Validate --> Registry[Registry.RecordHeartbeat]
```

The sampler runs beside the client, sharing the same root context. On shutdown
the root context is cancelled, both goroutines return, and `wg.Wait()` waits for
both.

## 3. Files changed

| File | Responsibility | What changed |
|---|---|---|
| `internal/agent/client.go` | Agent client | Added the `Sampler` interface, `sampler` field, `SetSampler`, `latestSnapshot`, and heartbeat construction from the snapshot. |
| `internal/agent/client_test.go` | Client tests | Fake coordinator now records heartbeats; added a fake sampler and tests for live values and RAM clamping. `gofmt` alignment fixes. |
| `cmd/agent/main.go` | Agent wiring | Creates a sampler, runs it with the root context, injects it into the client, and waits for it on shutdown. |
| `internal/metrics/sampler.go` | Sampler | Only `gofmt` alignment (no behavior change). |
| `docs/with-tasks-explained/task-013-live-heartbeat.md` | This document | Created. |
| `docs/with-tasks-explained/README.md` | Index | Added task 013. |

## 4. Functions and methods explained

### `type Sampler interface { Latest() metrics.Snapshot }`

- Where: `internal/agent/client.go`.
- Purpose: the injectable seam between the client and real metrics.
- Who satisfies it: `*metrics.Sampler` (production) and `*fakeSampler` (tests).
- Why an interface: `metrics.Sampler` measures with gopsutil; tests would be
  flaky and slow if they had to use it, so the client depends on the one
  behavior it needs.

### `func (c *Client) SetSampler(s Sampler)`

- Stores the sampler on the client. It mirrors the existing
  `SetHeartbeatInterval` seam and must be called before `Run`. A nil sampler is
  allowed and keeps the placeholder behavior.

### `func (c *Client) latestSnapshot(s specs.Specs) metrics.Snapshot`

- Purpose: produce the snapshot for one heartbeat.
- Steps:
  1. If `c.sampler == nil`, return `{CPUPercent: 0, RAMTotalBytes: s.TotalRAM,
     RAMAvailableBytes: s.TotalRAM}` (the old placeholder, still valid input for
     `Heartbeat.Validate`).
  2. Otherwise call `c.sampler.Latest()`.
  3. If `RAMAvailableBytes > RAMTotalBytes`, set it to `RAMTotalBytes`.
- Why clamp in the client: the client owns the wire payload. Whatever the
  sampler returns, the agent must never send an impossible value and trigger a
  400 from the coordinator.

### Heartbeat construction in `Run`

```go
snap := c.latestSnapshot(s)
hb := api.Heartbeat{
    WorkerID:          c.id.WorkerID,
    Seq:               seq,
    SentAt:            time.Now(),
    AgentVersion:      "",
    CPUPercent:        snap.CPUPercent,
    RAMTotalBytes:     snap.RAMTotalBytes,
    RAMAvailableBytes: snap.RAMAvailableBytes,
    ActiveTasks:       0,
    LoadedModels:      []string{},
}
```

`ActiveTasks` and `LoadedModels` already existed in `api.Heartbeat` and in
`registry.View.Last`; the agent does not track tasks or models yet, so they stay
`0` and `[]`.

### `cmd/agent/main.go` wiring

```go
sampler := metrics.NewSampler("")
wg.Add(1)
go func() {
    defer wg.Done()
    sampler.Run(ctx, 2*time.Second)
}()

client := agent.NewClient(*coordinator, *dataDir, slog.Default())
client.SetSampler(sampler)
wg.Add(1)
go func() {
    defer wg.Done()
    client.Run(ctx, *token, s)
}()
```

The sampler is only started in non-standalone mode (when a coordinator is
configured), because standalone mode never heartbeats.

## 5. Algorithms and logic

No formal algorithm. Two small decision rules:

1. **Snapshot selection:** sampler if present, otherwise specs placeholder.
2. **Clamp:** `available = min(available, total)`.

Both are O(1).

## 6. Engineering decisions

| Decision | Why we chose it | Alternative | Trade-off |
|---|---|---|---|
| Interface seam in `internal/agent` | Tests need deterministic numbers without gopsutil | Depend on `*metrics.Sampler` | One extra small type |
| Fallback to specs when sampler is nil | Existing tests and standalone-style runs keep valid heartbeats | Send zeros | Placeholder values if wiring forgets the sampler |
| Clamp in the client | The client owns the wire format | Clamp in sampler or coordinator | Duplicate-ish safety if both clamp |
| Sampler started with root ctx | One cancellation stops everything | Separate sampler context | No independent sampler shutdown |
| Include sampler in `wg` | Graceful shutdown waits for it | Fire-and-forget goroutine | Slightly longer shutdown |

## 7. Go concepts and patterns learned

- **Consumer-side interface:** the client declares the interface it needs
  (`Sampler`) instead of importing a concrete dependency.
- **Implicit interface satisfaction:** `*metrics.Sampler` satisfies `Sampler`
  because it has `Latest() metrics.Snapshot` — no `implements` keyword.
- **Dependency injection via setter:** keeps `NewClient` unchanged for existing
  callers.
- **`sync.WaitGroup`:** waits for both the sampler and the client goroutines on
  shutdown.
- **Value semantics:** `metrics.Snapshot` is copied into the heartbeat; the
  client cannot mutate sampler state (and `Latest` already returns a copy).

## 8. Testing explained

Tests added in `internal/agent/client_test.go`:

- `TestClientHeartbeatUsesSamplerSnapshot` — a fake sampler returns
  `CPUPercent=33`, `RAMTotal=8e9`, `RAMAvailable=4e9`; the test captures the
  heartbeat sent to the fake coordinator and asserts those exact values.
- `TestClientHeartbeatClampsRAMAvailableToTotal` — the fake returns
  `RAMAvailable=9e9 > RAMTotal=8e9`; the test asserts the heartbeat carries
  `8e9`, never more than total.

The fake coordinator (`fakeCoord`) was extended with an `hbs []api.Heartbeat`
slice and an `hbsCopy()` accessor so tests can inspect what was sent.

The existing Step 1.8 tests were not removed. They still run without a sampler
and therefore cover the fallback path.

Commands executed and results:

```text
$ gofmt -l ./cmd ./internal
(no output)

$ go vet ./...
VET_EXIT=0

$ go test -race -count=1 ./...
ok  	node-agent/cmd/agent	2.913s
?   	node-agent/cmd/coordinator	[no test files]
ok  	node-agent/internal/agent	3.989s
ok  	node-agent/internal/api	3.453s
ok  	node-agent/internal/coordinator	5.043s
ok  	node-agent/internal/coordinator/registry	5.684s
ok  	node-agent/internal/coordinator/store	3.934s
ok  	node-agent/internal/metrics	4.154s
ok  	node-agent/internal/server	2.262s
?   	node-agent/internal/specs	[no test files]
?   	node-agent/migrations	[no test files]
TEST_EXIT=0
```

Before merging, the required `-count=3` run was executed too (see the merge
report).

## 9. Execution walkthrough

Real manual run: coordinator on `:9090` (in-memory, `TC_ADMIN_KEY=test-admin-key`),
one join token, one built agent binary:

```text
$ /tmp/agent -coordinator "http://localhost:9090" -token "$TOKEN"
time=2026-12-02T12:37:58.246+03:00 level=INFO msg="agent http server listening" addr=127.0.0.1:8080
```

First list after registration and a heartbeat:

```text
$ curl -s localhost:9090/v1/workers | jq -c '.[] | {id, hostname, status, "last.cpu_percent": .last.cpu_percent, "last.ram_total_bytes": .last.ram_total_bytes, "last.ram_available_bytes": .last.ram_available_bytes, "last.active_tasks": .last.active_tasks, "last.loaded_models": .last.loaded_models}'
{"id":"wrk_7bed04b71cfc","hostname":"Nebas-MacBook-Pro.local","status":"online","last.cpu_percent":65.08228905803334,"last.ram_total_bytes":8589934592,"last.ram_available_bytes":2500763648,"last.active_tasks":0,"last.loaded_models":[]}
```

Two curls 10 seconds apart with `yes > /dev/null &` running:

```text
CURL1:
{"id":"wrk_7bed04b71cfc","status":"online","last.cpu_percent":49.613774805433145,"last.ram_total_bytes":8589934592,"last.ram_available_bytes":2476122112,"last.active_tasks":0,"last.loaded_models":[]}
CURL2 (after yes > /dev/null):
{"id":"wrk_7bed04b71cfc","status":"online","last.cpu_percent":59.7019950133876,"last.ram_total_bytes":8589934592,"last.ram_available_bytes":2521124864,"last.active_tasks":0,"last.loaded_models":[]}
KILLED_YES=137
```

CPU changed (49.6% → 59.7%), RAM available changed, and `ram_available_bytes`
stayed below `ram_total_bytes`.

## 10. Important lessons

- The client should build the wire payload from a snapshot, not from scattered
  fields.
- Clamping at the producer prevents predictable 400s at the consumer.
- An interface seam with a nil fallback keeps old tests meaningful while new
  tests stay deterministic.
- Start background workers with the same root context and wait for them on
  shutdown.

## 11. Questions to test my understanding

1. Why does the client depend on a local `Sampler` interface instead of
   `*metrics.Sampler`?
2. What happens if `SetSampler` is never called, and why is the fallback still a
   valid heartbeat?
3. Why clamp in the client rather than in the coordinator?
4. Why is the sampler only started when a coordinator is configured?
5. What would happen on shutdown if the sampler were not added to the
   `WaitGroup`?

## 12. Future considerations

- **Necessary now:** none beyond the current wiring.
- **Potential later:** report `active_tasks` and `loaded_models` from real agent
  state; report disk free in the heartbeat; refresh specs periodically.
- **Unnecessary complexity now:** a metrics registry, prometheus exporters, or
  per-metric history.
