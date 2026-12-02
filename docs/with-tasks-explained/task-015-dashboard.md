# Task 015 — Next.js Worker Dashboard (Step 2.4)

## 1. Task overview

- **Task ID:** `task-015`
- **Project step:** Step 2.4
- **Problem being solved:** The coordinator exposes JSON, but there was no
  human-friendly way to see the workers, their live metrics, or whether a
  heartbeat had gone stale.
- **Goal:** Build a small Next.js dashboard in `web/`:
  - Log in with the Step 2.3 admin password.
  - Proxy `/api/*` to `http://localhost:9090/*` so cookies stay same-origin.
  - Show every worker with name, label, status, relative last-seen time, CPU %,
    free RAM in GB, loaded models, and active tasks.
  - Refresh every 3 seconds and stop the timer when the component unmounts.
  - Colour statuses: green online, amber stale, red offline, grey pending.
- **Why it is necessary in the overall project:** This is the first user-facing
  surface of the platform. It turns coordinator state into something an operator
  can read at a glance.
- **Previous task or dependency:** task-014 (admin login and session cookie);
  task-013 (live heartbeat numbers); task-003 (worker list shape).

## 2. Architecture and workflow

```mermaid
flowchart LR
    Browser[Browser :3000] -->|GET /| Home[Next.js home page]
    Browser -->|POST /api/v1/admin/login| Proxy[Next.js rewrite]
    Proxy -->|POST /v1/admin/login| Coord[Coordinator :9090]
    Coord -->|Set-Cookie tc_session| Browser
    Home -->|getWorkers every 3s| Proxy
    Proxy -->|GET /v1/workers + cookie| Coord
    Coord -->|JSON worker list| Home
    Home --> Table[WorkersTable]
```

The browser only talks to `localhost:3000`. Next.js rewrites `/api/:path*` to
the coordinator, so the `tc_session` cookie is same-origin and no CORS
configuration is needed.

Status itself is computed by the coordinator on every read (`online` under 15s,
`stale` under 45s, `offline` after that, `pending` before the first heartbeat).
The dashboard simply displays the value it receives.

## 3. Files changed

| File | Responsibility | What changed |
|---|---|---|
| `web/` | Next.js app | Generated with `create-next-app` (TypeScript, Tailwind, App Router, `src/`). |
| `web/next.config.ts` | Proxy | Added the `/api/:path*` rewrite to `http://localhost:9090/:path*`. |
| `web/src/lib/api.ts` | API client | `Worker`/`Heartbeat` types, `getWorkers()`, `login()`, 401 redirect. |
| `web/src/components/WorkersTable.tsx` | Table | Polling, relative time, status colours, all columns, empty/loading/error states. |
| `web/src/app/page.tsx` | Home | Renders the table inside the page shell. |
| `web/src/app/login/page.tsx` | Login | Password form, error handling, redirect after success. |
| `web/src/app/layout.tsx` | Layout | Title/description metadata changed to Team Compute. |
| `Makefile` | Commands | Added `web-install`, `web-dev`, `web-build`, `web-lint`. |
| `README.md` | Docs | Added a "Run the dashboard" section. |
| `web/go.mod` | Go module boundary | Keeps the root module's `./...` patterns out of `web/node_modules`. |
| `internal/agent/client_test.go` | Test robustness | Widened one 500ms wait to 5s after a load-related flake. |
| `docs/with-tasks-explained/task-015-dashboard.md` | This document | Created. |
| `docs/with-tasks-explained/README.md` | Index | Added task 015. |

## 4. Functions and methods explained

### `getWorkers(): Promise<Worker[]>`

- Fetches `/api/v1/workers` with `credentials: "same-origin"` so the session
  cookie is sent through the rewrite.
- Uses `cache: "no-store"`; a dashboard must not show a cached list.
- On `401` it performs a full navigation to `/login` and throws, so the table
  does not render an empty list as if it were real data.
- On any other non-2xx response it throws an error with the status code.
- On success it returns the parsed JSON as `Worker[]`.

### `login(password: string): Promise<boolean>`

Posts `{"password": ...}` to `/api/v1/admin/login`. The coordinator sets the
`HttpOnly` cookie; JavaScript never sees the session id. Returns `res.ok` so the
login page can show "Wrong password" without inspecting the body.

### Types in `web/src/lib/api.ts`

`Heartbeat` mirrors `internal/api.Heartbeat` and `Worker` mirrors
`internal/coordinator/registry.View`. Field names stay snake_case on purpose:
they are the wire format, and renaming them in TypeScript would only hide the
mapping.

`labels` is typed as `Record<string, string> | null` because Go can send `null`
for a nil map.

### `WorkersTable`

- State: `workers`, `error`, `loaded`.
- `useEffect` defines an async `refresh`, calls it once, then every 3 seconds
  with `setInterval`.
- A `cancelled` flag prevents a late response from updating an unmounted
  component.
- Cleanup sets `cancelled = true` and calls `clearInterval(timer)`.
- `relativeTime(iso)` turns `last_seen` into `just now`, `12s ago`, `3m ago`,
  and treats Go's zero time (`0001-01-01…`) as `never`.
- `statusClasses(status)` returns the Tailwind classes for the badge:
  - online: green
  - stale: amber
  - offline: red
  - anything else (including pending): grey
- `labelsText` prints `key=value` pairs separated by commas, or `—`.
- `freeRAMGB` divides `last.ram_available_bytes` by `1_000_000_000` and keeps one
  decimal.
- `loaded_models` is joined with commas, or `—` when empty.

### `LoginPage`

- Client component with `password`, `error`, and `pending` state.
- Submits through `login()`, then `router.push("/")` and `router.refresh()`.
- Keeps the password only in component state and never logs it.
- `autoComplete="current-password"` lets password managers work.

### `next.config.ts` rewrite

```ts
async rewrites() {
  return [
    {
      source: "/api/:path*",
      destination: "http://localhost:9090/:path*",
    },
  ];
}
```

This is a server-side proxy: the browser sees one origin, and the cookie set by
`/api/v1/admin/login` is stored for `localhost:3000`.

## 5. Algorithms and logic

- **Polling loop:** one immediate fetch, then every 3 seconds; cancelled on
  unmount. O(1) per tick plus rendering O(n) rows.
- **Relative time:** `now - last_seen` in seconds, then a ladder of thresholds
  (5s, 60s, 3600s, 86400s). Recomputed on every render, so it advances with each
  poll.
- **Status colour:** a switch over four known values with a grey default, so an
  unknown future status still renders safely.
- **RAM conversion:** decimal GB (`1e9`), matching how the project describes
  memory elsewhere.

## 6. Engineering decisions

| Decision | Why we chose it | Alternative | Trade-off |
|---|---|---|---|
| Next.js rewrite proxy | Same-origin cookies, no CORS | Call `:9090` directly with CORS | Next.js must run beside the coordinator |
| Client-side polling every 3s | Simple, works with HttpOnly cookies, easy to reason about | Server components, SSE, WebSocket | Up to 3s stale; one request per client per tick |
| `cache: "no-store"` | A status page must be live | Default fetch caching | More requests |
| Full navigation on 401 | Drops stale client state after logout/expiry | `router.push` from the lib | Loses in-memory UI state (intended) |
| Types kept snake_case | Mirrors the Go JSON exactly | camelCase mapping layer | Slightly un-idiomatic TypeScript |
| Status from coordinator | One source of truth for thresholds | Recompute ages in the browser | Browser clocks never decide status |
| Badge colour via classes | Readable at a glance | Text only | Colour alone is not accessible; text label is still present |
| No frontend test framework yet | Manual verification covers this step | Playwright/Jest now | Regressions need manual checks |

## 7. Go and TypeScript concepts learned

- **Wire contracts across languages:** Go struct tags (`json:"cpu_percent"`)
  define the TypeScript field names. Changing one side breaks the other.
- **`null` vs empty:** a nil Go map serialises as `null`, not `{}`; the type
  reflects that.
- **Reverse proxy via rewrites:** Next.js forwards requests server-side, which
  keeps cookies same-origin and avoids CORS.
- **`useEffect` cleanup:** an interval plus a `cancelled` flag is the standard
  pattern for polling components.
- **Controlled forms:** React state drives the password input.
- **Tailwind utility classes:** status colour is data-driven by selecting a
  class string, not by inline styles.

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

▲ Next.js 16.4.6 (Turbopack)
⚠ Warning: Next.js ignored pnpm-lock.yaml in /Users/admin because it is outside the current Git repository (/Users/admin/Desktop/node-agent).
 To use this directory, set `turbopack.root` in your Next.js config.

✓ Running next.config.ts took 419ms
- Cache Components enabled
- Partial Prefetching enabled

  Creating an optimized production build ...
✓ Compiled successfully in 11.9s
  Running TypeScript ...
  Finished TypeScript in 7.1s ...
✓ Generating static pages using 3 workers (5/5) in 364ms
  Finalizing page optimization ...

Route (app)
┌ ○ /
├ ○ /_not-found
└ ○ /login

○  (Static)  prerendered as static content
BUILD_EXIT=0
```

The `pnpm-lock.yaml` warning comes from a lockfile in `/Users/admin`, above this
repository. It is informational and does not affect this app.

The Go suite was not changed by this step, but it is still run before merging
(see the merge report). Two small fixes were needed once `web/` existed:

- `npm` installs a dependency that happens to contain a Go package
  (`web/node_modules/flatted/golang/pkg/flatted`). Go's `./...` pattern walks
  into it, so `go test ./...` tried to test a third-party package. An empty
  `web/go.mod` creates a module boundary; the root commands skip it. CI does a
  fresh checkout without `node_modules`, so this mainly keeps local runs clean.
- The first `-count=3` run under load exposed a pre-existing timing flake in
  `TestClientRunNormalSeq` (`got 2 heartbeats, want >=3`). The test waited only
  500ms for three 10ms heartbeats. The deadline is now 5s; the assertion is
  unchanged.

Manual end-to-end check through the proxy, with three agents on distinct data
directories and ports:

```text
--- login page status ---
GET /login -> 200
--- login through /api proxy ---
{"ok":true}
LOGIN_STATUS=200
--- all three online (through proxy) ---
wrk_1888aa50f7a3  room-202  online  last_seen=2026-12-02T18:13:13.587623+03:00
wrk_47c4de9db912  room-203  online  last_seen=2026-12-02T18:13:13.588536+03:00
wrk_ac9182473026  room-201  online  last_seen=2026-12-02T18:13:13.587861+03:00
--- stopping agent2 (PID 66489) ---
KILL_EPOCH=1796224395
--- about 16s after kill ---
wrk_1888aa50f7a3  room-202  stale
wrk_47c4de9db912  room-203  online
wrk_ac9182473026  room-201  online
--- about 46s after kill ---
wrk_1888aa50f7a3  room-202  offline
wrk_47c4de9db912  room-203  online
wrk_ac9182473026  room-201  online
```

The status transitions are verified end to end through the Next.js `/api`
proxy. The actual badge colours were not visually checked in a browser during
this run; that visual check is left to the user. The colour mapping is in
`statusClasses` and is driven by exactly the three values shown above.

Cleanup check:

```text
--- cleanup ---
no agent
no coordinator
port 3000 free
```

## 9. Execution walkthrough

1. Generate the app:

   ```text
   $ npx create-next-app@latest web --ts --tailwind --eslint --app --src-dir --import-alias "@/*" --use-npm --no-turbopack --yes
   Success! Created web at /Users/admin/Desktop/node-agent/web
   ```

2. Start the coordinator with an admin password:

   ```text
   $ TC_ADMIN_PASSWORD='dash-pass' /tmp/coordinator -addr :9090
   time=... level=WARN msg="DATABASE_URL is not set; using in-memory storage"
   time=... level=INFO msg="coordinator listening" addr=:9090
   ```

3. Start the dashboard:

   ```text
   $ cd web && npm start -- -p 3000
   ✓ Ready in 383ms
   ```

4. Log in through the proxy, create three single-use join tokens with labels
   `lab=room-201`, `lab=room-202`, `lab=room-203`, and start three agents:

   ```text
   $ /tmp/agent -coordinator http://localhost:9090 -token "$TOKEN1" \
       -data-dir /tmp/tc-dash/a1 -listen 127.0.0.1:8081
   $ /tmp/agent -coordinator http://localhost:9090 -token "$TOKEN2" \
       -data-dir /tmp/tc-dash/a2 -listen 127.0.0.1:8082
   $ /tmp/agent -coordinator http://localhost:9090 -token "$TOKEN3" \
       -data-dir /tmp/tc-dash/a3 -listen 127.0.0.1:8083
   ```

5. Kill one agent and observe `online -> stale -> offline` at the 15s and 45s
   thresholds (outputs above).

The visual layout, colour rendering, and login form behaviour in a real browser
were not screenshotted; the user should open <http://localhost:3000> to confirm
them.

## 10. Important lessons

- A rewrite keeps cookies same-origin and removes CORS from the picture.
- Polling code must clear its interval and guard against late responses after
  unmount.
- Display status from the server, not from a browser clock; clock skew would
  make workers look stale or online incorrectly.
- `HttpOnly` cookies mean the frontend cannot read the session, and it should
  not try. The browser attaches it automatically.
- Types shared with a Go backend must follow the JSON tags, including `null`
  maps.
- Zero times from Go need special handling or the UI shows dates from year 1.
- A status badge should include text, not colour alone.

## 11. Questions to test my understanding

1. Why does the dashboard call `/api/v1/workers` instead of
   `http://localhost:9090/v1/workers` directly?
2. What happens to the session cookie when the login request goes through the
   rewrite?
3. Why is `cache: "no-store"` important for this page?
4. What bug appears if the interval is not cleared on unmount?
5. Why is `labels` typed as `Record<string, string> | null`?
6. Why does the table not compute `online`/`stale`/`offline` itself?
7. What does the `cancelled` flag protect against?
8. Why is a full navigation used on 401 instead of `router.push`?

## 12. Future considerations

- **Necessary soon:** add a logout action; verify the dashboard over HTTPS with a
  `Secure` cookie in any real deployment.
- **Potential later:** replace polling with SSE or WebSocket updates; add
  sorting, label filtering (Step 2.5), pagination, and a per-worker detail page;
  add Playwright tests for login, polling, and status colours.
- **Unnecessary complexity now:** a state management library, a component
  library, server-side rendering of live data, or a separate API gateway.
