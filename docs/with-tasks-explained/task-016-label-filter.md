# Task 016 — Label Filter on the Dashboard (Step 2.5)

## 1. Task overview

- **Task ID:** `task-016`
- **Project step:** Step 2.5
- **Problem being solved:** Join tokens already carry labels (for example
  `lab=room-204`), the coordinator stores them on the worker, and the dashboard
  already prints them. But once several rooms are enrolled there is no way to
  narrow the table to one room.
- **Goal:**
  - Enroll two workers with `lab=room-204` and `lab=room-205`.
  - Keep the existing label column visible.
  - Add a dropdown containing “All labels” plus every distinct label value
    currently present.
  - Filter the table to workers that have the selected value.
  - Show a clear empty state when nothing matches.
- **Why it is necessary in the overall project:** Labels are how operators group
  machines by room, pool, or hardware class. The filter is the first consumer of
  that metadata in the UI.
- **Previous task or dependency:** task-015 (dashboard table); task-009 (join
  tokens with labels); task-013 (worker labels reach the list endpoint).

## 2. Architecture and workflow

```mermaid
flowchart TD
    Tokens[Join tokens: lab=room-204, lab=room-205] --> Register
    Register[Agent registration] --> Registry[(Registry labels map)]
    Registry --> List[GET /v1/workers]
    List --> Proxy[Next.js /api rewrite]
    Proxy --> Fetch[getWorkers every 3s]
    Fetch --> Workers[workers state]
    Workers --> Options[labelOptions = distinct values, sorted]
    Workers --> Filter{labelFilter empty?}
    Filter -->|yes| All[visibleWorkers = workers]
    Filter -->|no| Match[visibleWorkers = workers with that value]
    Options --> Select[Dropdown: All labels + values]
    Select --> Filter
    All --> Table[Table rows]
    Match --> Table
```

The filter is entirely client-side. The coordinator and its JSON are unchanged;
the same worker list can drive any number of UI filters.

## 3. Files changed

| File | Responsibility | What changed |
|---|---|---|
| `web/src/components/WorkersTable.tsx` | Table + filter | Added `labelFilter` state, derived `labelOptions`, derived `visibleWorkers`, a controlled `<select>`, filtered rows, and a no-match empty state. |
| `docs/with-tasks-explained/task-016-label-filter.md` | This document | Created. |
| `docs/with-tasks-explained/README.md` | Index | Added task 016. |

No Go files changed. The label column and the token-label plumbing already
existed.

## 4. Functions and methods explained

### `labelFilter` state

```tsx
const [labelFilter, setLabelFilter] = useState("");
```

An empty string means “All labels”. The value is the label **value**, not the
`key=value` pair, so selecting `room-204` matches any worker whose labels contain
that value under any key.

### Derived `labelOptions`

```tsx
const labelOptions = Array.from(
  new Set(workers.flatMap((worker) => Object.values(worker.labels ?? {}))),
).sort();
```

- `flatMap` collects every value from every worker's label map.
- `new Set` removes duplicates.
- `Array.from` turns the set back into an array.
- `.sort()` gives the dropdown a stable alphabetical order.

This is recomputed on every render, including after each 3-second refresh, so a
newly enrolled room appears in the dropdown automatically.

### Derived `visibleWorkers`

```tsx
const visibleWorkers =
  labelFilter === ""
    ? workers
    : workers.filter((worker) =>
        Object.values(worker.labels ?? {}).includes(labelFilter),
      );
```

No separate state is stored for the filtered list. Keeping only the filter value
in state means the table can never drift out of sync with the latest worker list.

### Controlled `<select>`

```tsx
<select
  value={labelFilter}
  onChange={(event) => setLabelFilter(event.target.value)}
>
  <option value="">All labels</option>
  {labelOptions.map((value) => (
    <option key={value} value={value}>{value}</option>
  ))}
</select>
```

React owns the selected value, so the dropdown and the table always agree.

### Empty states

- No workers at all: “No workers have registered yet.”
- Workers exist but none match: “No workers match the label “room-204”.”
- Loading: “Loading…”.

### Counter

The header shows `visibleWorkers.length of workers.length workers`, which makes
the effect of the filter obvious without hiding the total.

## 5. Algorithms and logic

- **Distinct values:** `flatMap` + `Set` + `sort`, O(L log L) for L label values.
- **Filtering:** one pass over workers, `Object.values(...).includes(value)`,
  O(W × K) for W workers and K labels per worker. Both are tiny at this scale.
- **Persistence across refreshes:** `labelFilter` lives outside the polling
  effect, so the 3-second refresh replaces `workers` but keeps the selection.
- **Missing labels:** `worker.labels ?? {}` handles Go's `null` map safely.

## 6. Engineering decisions

| Decision | Why we chose it | Alternative | Trade-off |
|---|---|---|---|
| Client-side filtering | Worker lists are small; no API change needed | Add `?label=` to `GET /v1/workers` | Every client downloads all workers |
| Match any label value | Works for `lab`, `pool`, `zone`, etc. without hard-coding a key | Filter only on `lab` | Two different keys with the same value both match |
| Derived `visibleWorkers` | Cannot drift from `workers` | `useState` for a filtered copy | Recomputes on each render (cheap) |
| Sorted distinct values | Predictable dropdown order | Insertion order | Slight cost per render |
| Keep selection on refresh | The table does not jump back to “All” every 3s | Reset on each poll | A removed label leaves an empty table until changed |
| Empty-state text | Explains why the table is empty | Blank table | A little more markup |

## 7. Go and TypeScript concepts learned

- **Derived state:** values computed from props/state during render are safer
  than duplicated state that must be synchronized manually.
- **`Set` for uniqueness:** the standard way to deduplicate before rendering.
- **`flatMap`:** combines “map each worker to its values” and “flatten one
  level” in one pass.
- **Controlled inputs:** `value` + `onChange` keeps React as the source of truth.
- **Null handling:** a nil Go map serialises to JSON `null`; `?? {}` normalizes
  it before `Object.values`.
- **Label semantics:** labels are an open-ended map, so the UI cannot assume a
  fixed key such as `lab`.

## 8. Testing explained

Frontend checks:

```text
$ npm run lint
> web@0.1.0 lint
> eslint

LINT_EXIT=0
```

```text
$ npm run build
> web@0.1.0 build
> next build

  Creating an optimized production build ...
✓ Compiled successfully in 1541ms
  Running TypeScript ...
  Finished TypeScript in 4.8s ...
✓ Generating static pages using 3 workers (5/5) in 328ms
  Finalizing page optimization ...

Route (app)
┌ ○ /
├ ○ /_not-found
└ ○ /login

BUILD_EXIT=0
```

Manual end-to-end data check with two labeled tokens and two agents:

```text
--- worker list through proxy: labels and status ---
wrk_024915985b95  labels={"lab":"room-204"}  status=online
wrk_d70d9eb6d9a3  labels={"lab":"room-205"}  status=online
--- distinct label values the dropdown will offer ---
room-204
room-205
--- simulated room-204 filter (same predicate as the component) ---
wrk_024915985b95  room-204
--- home page status ---
GET / -> 200
```

What is and is not verified:

- **Verified by curl:** both tokens carry the expected labels, both agents
  register and come online, `GET /api/v1/workers` returns both label maps, the
  distinct values are exactly `room-204` and `room-205`, and the filter predicate
  selects only the room-204 worker.
- **Not verified by curl:** the actual `<select>` rendering, the click/change
  interaction, and the visual empty state. Those are browser behaviour and were
  checked only by code inspection. The user should open
  <http://localhost:3000>, choose each label, and confirm the table shrinks to
  one row.

The Go suite is unaffected by this step but still runs before merging (see the
merge report).

## 9. Execution walkthrough

1. Start the coordinator with an admin password and the dashboard on `:3000`
   (same setup as task-015).
2. Log in through the proxy:

   ```text
   $ curl -s -c /tmp/tc-labels-cookies.txt -X POST http://localhost:3000/api/v1/admin/login \
       -H 'Content-Type: application/json' -d '{"password":"labels-pass"}'
   {"ok":true}
   LOGIN_STATUS=200
   ```

3. Create one token per room:

   ```text
   $ curl -s -b /tmp/tc-labels-cookies.txt -X POST http://localhost:3000/api/v1/join-tokens \
       -H 'Content-Type: application/json' \
       -d '{"ttl_seconds":3600,"max_uses":1,"labels":{"lab":"room-204"}}'
   T1_LEN=64

   $ curl -s -b /tmp/tc-labels-cookies.txt -X POST http://localhost:3000/api/v1/join-tokens \
       -H 'Content-Type: application/json' \
       -d '{"ttl_seconds":3600,"max_uses":1,"labels":{"lab":"room-205"}}'
   T2_LEN=64
   ```

4. Enroll two agents on distinct data directories and ports:

   ```text
   $ /tmp/agent -coordinator http://localhost:9090 -token "$T1" \
       -data-dir /tmp/tc-labels/a1 -listen 127.0.0.1:8084
   $ /tmp/agent -coordinator http://localhost:9090 -token "$T2" \
       -data-dir /tmp/tc-labels/a2 -listen 127.0.0.1:8085
   ```

5. Read the list through the proxy and inspect labels (outputs above).

6. In the browser, the dropdown shows “All labels”, `room-204`, and `room-205`.
   Selecting `room-204` leaves one row.

Cleanup:

```text
--- cleanup ---
no agent
no coordinator
port 3000 free
```

## 10. Important lessons

- Labels are an open map. Filtering on values keeps the UI useful without
  hard-coding `lab`.
- Derived state avoids a whole class of “filtered list is stale” bugs.
- Client-side filtering is the right call until the list is large; then move the
  predicate to the API.
- Always handle a nil map from Go.
- A filter needs an explicit empty state, or users cannot tell “no matches” from
  “still loading” or “no workers”.
- Keep the selected filter across polling refreshes, or the UI fights the user
  every 3 seconds.

## 11. Questions to test my understanding

1. Why does `labelFilter` store a value such as `room-204` rather than a
   `key=value` string?
2. Why is `visibleWorkers` computed during render instead of stored in state?
3. What does `worker.labels ?? {}` protect against?
4. How does a newly enrolled room appear in the dropdown without a page reload?
5. Why does the filter match a worker that has `pool=room-204` as well as one
   with `lab=room-204`?
6. What happens if the selected label disappears from every worker?
7. When would server-side filtering become preferable?

## 12. Future considerations

- **Necessary now:** none.
- **Potential later:** put the filter in the URL (`?label=room-204`) so it can be
  shared and survive a reload; support multi-select and label keys; add sorting
  by name or CPU; add a text search; move filtering into the coordinator once
  the worker count makes full-list downloads expensive.
- **Unnecessary complexity now:** a query language, faceted search, or a state
  management library for one dropdown.
