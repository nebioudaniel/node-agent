# Task 017 — Phase 3 Housekeeping (Step 0)

## 1. Task overview

- **Task ID:** `task-017`
- **Project step:** Phase 3, Step 0
- **Problem being solved:** Three pieces of debt had to be cleared before model
  work began:
  1. `README.md` described the project as "early development (Phase 0)" and did
     not mention the dashboard, admin login, labels, or how to run all three
     components.
  2. `EVERYTHING_EXPLAINED.md` still opened with a stale "Phase 0 / Steps
     1.1–1.2" snapshot and listed long-since-implemented work as missing.
  3. The `workers.status` column in PostgreSQL was written once at registration
     and never updated again. Status is computed from `last_seen` on every read,
     so the column could only ever go stale.
- **Goal:** make the docs tell the truth about the current code, and remove the
  dead column plus every code path that referenced it.
- **Why it is necessary in the overall project:** Phase 3 adds a model registry,
  a download store, and a process supervisor. Those build on a clean baseline;
  carrying a misleading README and an unused column into that work would make
  the diff and the schema confusing.
- **Previous task or dependency:** task-016 (Phase 2 complete, `main` clean and
  CI green).

## 2. Architecture and workflow

Removing `workers.status` has no runtime effect, because status was already
derived. The flow before/after:

```mermaid
flowchart TD
    HB[Heartbeat arrives] --> Add[Registry.Add updates LastSeen]
    Add --> Dirty[mark id dirty for persistence]
    Dirty --> Flush[batched TouchLastSeen -> last_seen_at]
    Read[GET /v1/workers] --> List[Registry.List]
    List --> StatusFor[StatusFor(last_seen, now)]
    StatusFor --> View[pending / online / stale / offline]
```

The database now stores only facts (`last_seen_at`), never a derived judgement.
That keeps a single source of truth.

## 3. Files changed

| File | Responsibility | What changed |
|---|---|---|
| `README.md` | Project front page | Rewritten: current state (Phase 2 complete), component table, coordinator/agent/dashboard run instructions, flags, env vars, HTTP API table, security notes. |
| `EVERYTHING_EXPLAINED.md` | Long-form engineering notebook | Replaced the Phase 0 status stub, the "Current accomplishments" checklist, the architecture diagram, the component-responsibility table, the testing/gaps section, the decisions section, and the future-work section with accurate Phase 2 content. |
| `migrations/002_drop_worker_status.sql` | New goose migration | `ALTER TABLE workers DROP COLUMN status` (down re-adds it). |
| `internal/coordinator/registry/registry.go` | Stored record | Removed `Worker.Status`; removed `w.Status = StatusFor(...)` from `Add`; removed `Status: "pending"` from `NewWorker`. |
| `internal/coordinator/store/postgres.go` | PostgreSQL persistence | Removed `status` from the `INSERT ... ON CONFLICT`, from the `SELECT`, and from `rows.Scan`. |
| `internal/coordinator/store/postgres_test.go` | Store tests | Removed `Status: "pending"` from the two `registry.Worker` literals. |
| `.gitignore` | Ignore rules | Added `*.gguf` and `models/` so model files can never be committed. |
| `docs/with-tasks-explained/task-017-housekeeping.md` | This document | Created. |
| `docs/with-tasks-explained/README.md` | Index | Added task 017. |

## 4. Functions and methods explained

### `registry.Add` (modified)

```go
func (r *Registry) Add(id string, hb api.Heartbeat, now time.Time) ...
```

Previously it also did `w.Status = StatusFor(now, now)`. That line was removed.
The method still updates `RAMTotalBytes`, `LastSeen`, `Last`, and marks the id
dirty for the persistence flush. Removing the write is safe because
`Registry.Get`/`List` call `toView`, which always recomputes `StatusFor`.

### `Registry.NewWorker` (modified)

```go
func (r *Registry) NewWorker(id string, ...) *Worker
```

The returned struct no longer sets `Status: "pending"`. A freshly registered
worker has a zero `LastSeen`, and `StatusFor(zero, now)` already returns
`"pending"`, so behaviour is unchanged.

### `Postgres.SaveWorker` (modified)

The `INSERT INTO workers (...)` column list dropped `status`, the parameter list
shrank from `$1..$12` to `$1..$11`, and the `ON CONFLICT ... status =
EXCLUDED.status` clause was removed. Everything else (labels JSON, secret hash,
nullable `last_seen_at`, agent version) is unchanged.

### `Postgres.LoadWorkers` (modified)

The `SELECT` no longer reads `status`, and `rows.Scan` no longer passes
`&w.Status`. Because `Worker` no longer has that field, this had to change in
lockstep with the struct.

### `StatusFor` (unchanged)

Still the only place status is decided. Kept pure (`lastSeen`, `now`), still
boundary-tested. This task deliberately did **not** touch it.

## 5. Algorithms and logic

No new algorithm. The change is a schema cleanup plus doc rewrite. The relevant
logic is the existing derivation:

- `lastSeen` zero → `pending`
- `now - lastSeen < 15s` → `online`
- `< 45s` → `stale`
- otherwise → `offline`

Because the value is recomputed on every read, there is no background process
that must remember to update a stored column. This removes a class of bug
(stored value drifting from reality) rather than adding logic.

## 6. Engineering decisions

| Decision | Why we chose it | Alternative | Trade-off |
|---|---|---|---|
| Drop `workers.status` instead of maintaining it | Status is derived from `last_seen_at`; a stored copy is redundant and can go stale. | Update `status` on every heartbeat/sweep. | On every list read we recompute status (cheap: a few comparisons). |
| Ship the drop as a new migration `002` | Existing databases keep their history; goose applies the change incrementally. | Edit `001_init.sql` in place. | Slightly more migration files; correct for any deployed DB. |
| Rewrite `EVERYTHING_EXPLAINED.md` sections rather than append | The file is a "current state" notebook; stale sections actively mislead. | Add a "Phase 2 update" section at the bottom. | Old text is lost; git history preserves it. |
| Add `*.gguf` / `models/` to `.gitignore` now | Model files are gigabytes and must never enter git; the rule is needed before Step 3.1. | Rely on discipline. | None meaningful. |

## 7. Go concepts and patterns learned

- **Derived vs. stored state.** A field that is a pure function of other fields
  should usually not be stored. Storing it creates two sources of truth.
- **Schema and code move together.** Removing a struct field forces the SQL
  `SELECT`/`INSERT`/`Scan` to change in the same commit; the compiler catches
  most of it, and the Postgres integration test catches the rest.
- **Embedded migrations.** Goose reads `migrations/FS`; adding `002_*.sql`
  requires no Go change beyond the file existing.
- **Pure functions pay off.** `StatusFor` could be left untouched because it
  never depended on the stored field.

## 8. Testing explained

**Commands executed (real output):**

```text
$ gofmt -l ./cmd ./internal
(no output)
$ go vet ./...
VET_EXIT=0
$ go test -race -count=3 ./...
ok  	node-agent/cmd/agent	3.492s
ok  	node-agent/internal/agent	11.467s
ok  	node-agent/internal/api	8.247s
ok  	node-agent/internal/coordinator	33.349s
ok  	node-agent/internal/coordinator/registry	9.331s
ok  	node-agent/internal/coordinator/store	4.375s
ok  	node-agent/internal/metrics	4.928s
ok  	node-agent/internal/server	3.197s
TEST_EXIT=0
```

**PostgreSQL integration tests (require a real DB, skipped otherwise):**

```text
$ TC_TEST_DB='postgres://postgres:dev@127.0.0.1:55432/tc_step0_test?sslmode=disable' \
    go test -race -count=1 -v ./internal/coordinator/store
2026/12/03 11:16:58 OK   001_init.sql (61.38ms)
2026/12/03 11:16:58 OK   002_drop_worker_status.sql (28.3ms)
--- PASS: TestPostgresSaveLoadAndTouchLastSeen (0.43s)
--- PASS: TestPostgresTokenConsumeRules (0.17s)
--- PASS: TestPostgresConcurrentConsumeHonorsMaxUses (0.26s)
--- PASS: TestPostgresStoresNoPlainSecrets (0.18s)
PASS
```

The integration run proves migration `002` applies cleanly on top of `001`, and
that save/load still round-trips all remaining columns.

**What the tests prove:** the struct/SQL change is consistent (save then load
still works), the migration runs on a fresh database, and nothing in the
registry or handler tests depended on `Worker.Status`.

## 9. Execution walkthrough

1. A worker registers. `NewWorker` returns a record with zero `LastSeen`.
2. `GET /v1/workers` → `List` → `toView` → `StatusFor(zero, now)` → `pending`.
3. A heartbeat arrives. `Add` sets `LastSeen = now` and marks the id dirty.
4. The flusher calls `TouchLastSeen`, writing only `last_seen_at`.
5. The next list read computes `online`. No column was read or written for
   status at any point.

## 10. Important lessons

- If a value can be computed from stored facts, prefer computing it.
- A schema change is a code change: struct, `INSERT`, `SELECT`, `Scan`, and
  tests must all move together, and only a real-DB test proves they do.
- Docs that describe a past milestone as "current" are worse than no docs,
  because they actively mislead the next reader.

## 11. Questions to test my understanding

1. Why is it safe to delete `workers.status` without changing the JSON the
   dashboard sees?
2. What would break if we removed the `ON CONFLICT ... last_seen_at` update
   while keeping `status`?
3. Why does migration `002` exist instead of editing `001_init.sql`?
4. If `StatusFor` were not pure, what extra work would this cleanup have
   required?
5. Which test would fail first if a `SELECT` column and a `Scan` destination
   drifted out of order?

## 12. Future considerations

- **Necessary now:** none beyond this step.
- **Later:** when task execution lands (Step 3.4+), worker status may need a
  separate "busy" dimension; that would be a new derived field, not a stored
  column.
- **Unnecessary at this stage:** persisting a cached status for read speed. The
  computation is trivial and the fleet is small.
