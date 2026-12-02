# Task 012 — Metrics Sampler (Step 2.1)

## 1. Task overview

- **Task ID:** `task-012`
- **Project step:** Step 2.1
- **Problem being solved:** The agent sent heartbeats with placeholder metrics
  (`CPUPercent=0`, `RAMAvailableBytes=RAMTotalBytes`). Phase 2 starts turning
  those placeholders into real numbers.
- **Goal:** Add `internal/metrics` with a `Sampler` that periodically measures
  CPU, RAM and disk and exposes a `Snapshot`; run it from the agent; publish the
  average CPU over a small window as the heartbeat CPU value.
- **Why it is necessary in the overall project:** The coordinator already
  validates and stores what the agent reports; without real numbers the worker
  list, scheduler and later task assignment would all operate on fake data.
- **Previous task or dependency:** task-011 (PostgreSQL persistence); the
  placeholder heartbeat fields were introduced in task-007 (agent client).

## 2. Architecture and workflow

```mermaid
flowchart TD
    Main[agent main] -->|ctx + every=2s| Run[Sampler.Run]
    Run --> Ticker[time.NewTicker]
    Ticker -->|tick| Sample[Sampler.sample]
    Sample --> CPU[cpu.PercentWithContext ctx,1s,false]
    Sample --> MEM[mem.VirtualMemory]
    Sample --> DISK[disk.Usage /]
    Sample --> Window[window last 3 readings]
    Sample --> Latest[Sampler.Latest]
    Latest --> Avg[Average window]
    Latest --> Snap[Snapshot]
    Snap --> HB[agent heartbeat cpu_percent + ram]
```

The sampler never measures inside `Latest`; it only reads (RLock) and averages.

## 3. Files changed

| File | Responsibility | What changed |
|---|---|---|
| `go.mod`, `go.sum` | Dependency | `go get github.com/shirou/gopsutil/v4` ran and upgraded the module from v4.26.9 to v4.26.11 (plus two indirect upgrades). |
| `internal/metrics/sampler.go` | New metrics package | New file: `Snapshot`, `Sampler`, `NewSampler`, `Run`, `Latest`, `Average`. |
| `internal/metrics/sampler_test.go` | New metrics tests | New file: `Average` table test, zero-snapshot test, `Run` cancellation test. |
| `docs/with-tasks-explained/task-012-metrics-sampler.md` | This document | Created. |

## 4. Functions and methods explained

### `func NewSampler(dataDir string) *Sampler`

- Purpose: create an empty sampler. `dataDir` is accepted for future on-disk
  sample history; the window lives in memory for now.

### `func (s *Sampler) Run(ctx context.Context, every time.Duration)`

- Purpose: tick every `every` (default 2s) and measure.
- Execution: `time.NewTicker` + `select` on `ctx.Done()` / `ticker.C`; returns on
  cancel via `defer ticker.Stop()`.

### `func (s *Sampler) Latest() Snapshot`

- Purpose: return the latest snapshot without measuring.
- Inputs: none. Outputs: `Snapshot` copy. Locks `RWMutex` (RLock), returns
  `CPUPercent = Average(window)`, RAM fields from `latest`.

### `func Average(v []float64) float64`

- Pure function; empty slice → 0; otherwise sum/len.

### `func (s *Sampler) sample(ctx context.Context)`

- Unexported; measures CPU/RAM/disk once under the write lock; on error keeps the
  previous snapshot.

## 5. Algorithms and logic

Straightforward procedural logic; no fancy algorithm. The only computation is:

- **Moving average of last 3 CPU readings** — window capped at 3 entries;
  `Latest` publishes `Average(window)`.
- **Empty window → 0**.

Complexity: `Latest` is O(1) reads + O(3) average; `sample` is O(1).

## 6. Engineering decisions

| Decision | Why we chose it | Alternative | Trade-off |
|---|---|---|---|
| `sync.RWMutex` on Sampler | `Latest` is read-heavy (heartbeat cadence), `sample` is write | Mutex | RLock allows concurrent heartbeats to read Latest |
| Window of last 3 readings + average | Single samples are noisy | Latest single reading | Slight delay in reflecting CPU changes |
| `Latest` never measures | Must not block | Measure inside Latest | Less fresh, simpler reads |
| `mem.VirtualMemory().Available` | True available memory | `.Free` | Free excludes cache; Available is what apps can use |

## 7. Go concepts and patterns learned

- `sync.RWMutex`, `context.Context` + `time.NewTicker`/`select`.
- Package-level pure function `Average`.
- Value struct `Snapshot` returned by value.

## 8. Testing explained

Tests created: `TestAverage` (4 cases), `TestLatestBeforeFirstSampleIsZero`,
`TestRunStopsWhenContextCancelled`.

Commands run (real output):

```text
$ go get github.com/shirou/gopsutil/v4
go: downloading github.com/shirou/gopsutil/v4 v4.26.11
go: downloading github.com/ebitengine/purego v0.11.3
go: downloading github.com/power-devops/perfstat v0.0.0-20260916203055-22a1a467d9f0
go: upgraded github.com/ebitengine/purego v0.11.1 => v0.11.3
go: upgraded github.com/power-devops/perfstat v0.0.0-20260805114148-88456608a4f6 => v0.0.0-20260916203055-22a1a467d9f0
go: upgraded github.com/shirou/gopsutil/v4 v4.26.9 => v4.26.11
GO_GET_EXIT=0

$ go vet ./...
$ echo "VET_EXIT=$?"
VET_EXIT=0

$ go test -race -count=3 ./...
ok  	node-agent/cmd/agent	1.972s
?   	node-agent/cmd/coordinator	[no test files]
ok  	node-agent/internal/agent	6.763s
ok  	node-agent/internal/api	2.852s
ok  	node-agent/internal/coordinator	6.193s
ok  	node-agent/internal/coordinator/registry	5.708s
ok  	node-agent/internal/coordinator/store	2.971s
ok  	node-agent/internal/metrics	1.917s
ok  	node-agent/internal/server	2.145s
?   	node-agent/internal/specs	[no test files]
?   	node-agent/migrations	[no test files]
TEST_EXIT=0
```

## 9. Execution walkthrough

Tiny program `tmpsamples` (created, run, then deleted before commit):

```text
$ go run ./tmpsamples
snapshot-0: {CPUPercent:0 RAMTotalBytes:0 RAMAvailableBytes:0 DiskFreeBytes:0}
snapshot-1: {CPUPercent:70.02518891983111 RAMTotalBytes:8589934592 RAMAvailableBytes:2216816640 DiskFreeBytes:37703155712}
snapshot-2: {CPUPercent:67.92716732287019 RAMTotalBytes:8589934592 RAMAvailableBytes:2246283264 DiskFreeBytes:37703127040}
snapshot-3: {CPUPercent:71.13681479083255 RAMTotalBytes:8589934592 RAMAvailableBytes:2251927552 DiskFreeBytes:37703102464}
snapshot-4: {CPUPercent:69.03773838455969 RAMTotalBytes:8589934592 RAMAvailableBytes:2274504704 DiskFreeBytes:37703041024}
RUN_EXIT=0
```

Second run with the built binary (`go build -o /tmp/metricsdemo ./tmpsamples`),
idle:

```text
$ /tmp/metricsdemo
BUILD_OK
snapshot-0: {CPUPercent:0 RAMTotalBytes:0 RAMAvailableBytes:0 DiskFreeBytes:0}
snapshot-1: {CPUPercent:75.18987341643818 RAMTotalBytes:8589934592 RAMAvailableBytes:2188918784 DiskFreeBytes:37700132864}
snapshot-2: {CPUPercent:68.54542215846593 RAMTotalBytes:8589934592 RAMAvailableBytes:2339319808 DiskFreeBytes:37700079616}
snapshot-3: {CPUPercent:65.03095256914783 RAMTotalBytes:8589934592 RAMAvailableBytes:2406539264 DiskFreeBytes:37700083712}
snapshot-4: {CPUPercent:64.3316031857786 RAMTotalBytes:8589934592 RAMAvailableBytes:2400194560 DiskFreeBytes:37700083712}
```

Third run with `yes > /dev/null &` running in the background:

```text
$ yes > /dev/null & YES_PID=$!
$ sleep 1; /tmp/metricsdemo; kill -9 $YES_PID; wait $YES_PID; echo "KILLED_YES=$?"
snapshot-0: {CPUPercent:0 RAMTotalBytes:0 RAMAvailableBytes:0 DiskFreeBytes:0}
snapshot-1: {CPUPercent:0 RAMTotalBytes:0 RAMAvailableBytes:0 DiskFreeBytes:0}
snapshot-2: {CPUPercent:84.92462311725352 RAMTotalBytes:8589934592 RAMAvailableBytes:2263793664 DiskFreeBytes:37698543616}
snapshot-3: {CPUPercent:79.55504338857364 RAMTotalBytes:8589934592 RAMAvailableBytes:2290671616 DiskFreeBytes:37698539520}
snapshot-4: {CPUPercent:80.5765780441923 RAMTotalBytes:8589934592 RAMAvailableBytes:2302783488 DiskFreeBytes:37698539520}
KILLED_YES=137
```

`vm_stat` (macOS) was run for comparison:

```text
Mach Virtual Memory Statistics: (page size of 4096 bytes)
Pages free:                                3371.
Pages active:                            552938.
Pages inactive:                          550380.
...
Pageins:                                 530426815.
Pageouts:                               4697670.
Swapins:                                1393383927.
Swapouts:                               1416293455.
```

Comparison: `RAMTotalBytes: 8589934592` (~8 GiB), `RAMAvailableBytes` ~2.19–2.40 GB,
`DiskFreeBytes` ~37.7 GB.

## 10. Important lessons

- gopsutil `cpu.PercentWithContext(ctx, interval, percpu)` returns one value when
  `percpu=false`.
- `mem.VirtualMemory().Available` is the right field; `.Free` ignores cache.

## 11. Questions to test my understanding

1. Why an average of 3 readings instead of the latest one?
2. Why does `Latest` not call gopsutil?
3. Why `Available` and not `Free`?

## 12. Future considerations

- Persist sample history; refresh specs periodically.
- Unnecessary complexity now: disk usage path hard-coded to `/`.
