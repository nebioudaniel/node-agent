# Task 032 — Phase 5A: Deploy and Install

**Task name:** Phase 5A deploy and install  
**Task ID:** task-032  
**Problem being solved:** There is no way to run the Team Compute Platform outside `go run` / `next dev`. Phase 5A packages the coordinator and web app as container images, provides a Compose stack with Caddy as a front door, cross-compiles the agent for all supported platforms, and ships service files, install docs, and an end-to-end smoke script so an operator can stand up a server and enroll a worker PC.
**Goal:** Deliver Phase 5A (deploy and install) — Docker images (coordinator, web), Compose stack with Caddy, agent cross-builds + checksums, systemd/launchd/Windows service files, INSTALL.md and CONTRIBUTOR.md docs, deploy/smoke.sh.
**Why necessary in the overall project:** The platform has reached Phase 4 (chat, SSE, model loading, worker management) but can only be exercised locally. Phase 5A is the "ship it" step: reproducible images, a multi-service stack, and a guided install path for operator + worker machines. It deliberately does NOT include roles, quotas, or contributor controls (Phase 5B).
**Previous task or dependency:** task-031 (acceptance test re-run). Phase 5A starts from main at `8cb99cc` and proceeds in three branches: `step-5a1-images`, `step-5a2-compose`, `step-5a3-agent-install`.

---

## 1. Task overview

Phase 5A has three steps, each on its own branch, each merged `--no-ff` into main:

| Step | Branch | What |
|------|--------|------|
| 5A.1 | `step-5a1-images` | Coordinator + web Dockerfiles, `/healthz` open route, env-configurable `/api/:path*` upstream (`COORDINATOR_URL`), `.dockerignore`, build/verify image sizes + non-root `docker run`. |
| 5A.2 | `step-5a2-compose` | `deploy/docker-compose.yml` (postgres:16 named volume + healthcheck, coordinator depends_on healthy, `DATABASE_URL`, `TC_ADMIN_PASSWORD` from `.env`, models volume at `TC_MODELS_DIR`), `deploy/Caddyfile` + `Caddyfile.https`, `deploy/.env.example` (names-only placeholders), `.env` gitignored, `${VAR:?error}` refusal, Secure-cookie-over-HTTPS rule with test, two documented modes, no published Postgres, full verification incl. SSE flush proof. |
| 5A.3 | `step-5a3-agent-install` | Makefile `dist` cross-compile (linux/amd64, linux/arm64, darwin/amd64, darwin/arm64, windows/amd64) with `-ldflags` version + `sha256` checksums, `file` output per binary, Windows build verified via build tags (no `syscall.Setpgid`), `deploy/agent/` systemd unit + launchd plist + Windows note (Task Scheduler), normal user never root, `Restart=on-failure`, syntax validation only (no install), `docs/INSTALL.md`, `docs/CONTRIBUTOR.md`, `deploy/smoke.sh` end-to-end curl script exiting non-zero on failure. |

---

## 2. Architecture and workflow

The deploy story:

1. **Operator** provisions a server with Docker Compose, copies `.env.example` to `.env`, edits passwords and `TC_PUBLIC_URL`, runs `docker compose up -d --build`. Caddy listens on one address (`:80` internal, mapped to `TC_SITE_PORT`), reverse-proxies `/api/*` and `/v1/*` to the coordinator (`flush_interval -1` so SSE chat tokens stream unbuffered) and everything else to the web app.
2. **Coordinator** waits for healthy Postgres (depends_on condition), runs with `DATABASE_URL`, `TC_ADMIN_PASSWORD`, `TC_PUBLIC_URL`, and mounts `models/` at `TC_MODELS_DIR`. It exposes an open `/healthz` (no data) used by its own HEALTHCHECK and Caddy.
3. **Worker PC** downloads the matching `dist/` binary from `make dist`, plus a `llama-server` binary, and runs `node-agent -coordinator http://SERVER:9090 -token <join token> -data-dir ... -llama-server ...`. It registers once (identity.json persists), heartbeats, opens the command WebSocket, and only ever runs model management + chat tasks — never arbitrary commands.
4. **Service management**: systemd unit (`Restart=on-failure`, normal user), launchd plist (per-user `RunAtLoad`/`KeepAlive`), Windows Task Scheduler at "Limited" run level. Never installed on the operator's machine during development — syntax validated only.

```mermaid
flowchart TD
    subgraph Compose Stack
    P[postgres:16]:::db
    C[coordinator]:::svc
    W[web]:::svc
    X[caddy]:::edge
    end
    X -- /api, /v1 (flush_interval -1) --> C
    X -- everything else --> W
    C -- DATABASE_URL --> P
    A[worker PC] -- http/https --> X
    A -- heartbeats + WS --> C
```

---

## 3. Files changed

| File | Responsibility | Why / What changed |
|------|---------------|--------------------|
| `Dockerfile` | Coordinator image | Multi-stage: `golang:1.26-alpine` build stage (CGO_ENABLED=0), distroless `static-debian12:nonroot` final, non-root `nonroot:nonroot` user, `/healthz` HEALTHCHECK via `/app/healthcheck`, no secrets, ~31 MB. |
| `deploy/healthcheck/main.go` | Tiny HTTP probe | No shell in distroless; performs `GET /healthz` and exits 0 only on 200. |
| `internal/coordinator/healthz.go` | `/healthz` route | Open (unauthenticated) route returning fixed `{"status":"ok"}`, no registry/model data. |
| `internal/coordinator/healthz_test.go` | Test | Verifies `/healthz` returns 200, fixed body, `application/json`, no cookies, no auth. |
| `internal/coordinator/server.go` | Routes + cookie | Registered `GET /healthz` before other routes; added `requestIsHTTPS()` and set session `Secure` only over TLS or `X-Forwarded-Proto=https`. |
| `internal/coordinator/cookie_test.go` | Cookie test | Table test: Secure=false over plain http/http-forwarded, Secure=true over https-forwarded (case-insensitive, multiple values). |
| `web/Dockerfile` | Web image | Next.js `output: standalone` build stage, `node:22-alpine` runner, non-root `nextjs` user, `node server.js`. |
| `web/.dockerignore` | Web build context | Excludes `.git`, `node_modules`, `.next`, `*.gguf`, `models/`, `docs`. |
| `web/next.config.ts` | Web rewrite | `output: "standalone"`; `/api/:path*` destination uses `process.env.COORDINATOR_URL || "http://coordinator:9090"`. |
| `web/package.json` / `package-lock.json` | Deps | `@types/node` `^20` → `^22` so vitest 5's peer range is satisfied and `npm ci` is reproducible. |
| `.dockerignore` | Coordinator build context | Excludes `.git`, `node_modules`, `*.gguf`, `models/`, `docs`, `deploy/docker-compose.yml`, `deploy/.env`. |
| `.gitignore` | Ignore rules | Added `/deploy/.env`, `/dist/`, un-ignored `docs/INSTALL.md` + `docs/CONTRIBUTOR.md`. |
| `deploy/docker-compose.yml` | Compose stack | postgres:16 (named volume + pg_isready healthcheck, unpublished), coordinator (depends_on healthy, DATABASE_URL, TC_ADMIN_PASSWORD from `.env`, models volume at `TC_MODELS_DIR`, TC_COORDINATOR_BIND/PORT), web, caddy; `${VAR:?error}` refusal; caddy port `TC_SITE_PORT`. |
| `deploy/Caddyfile` | Caddy HTTP | One address, `reverse_proxy web:3000`, `/api/*` + `/v1/*` → `coordinator:9090` with `flush_interval -1`. |
| `deploy/Caddyfile.https` | Caddy HTTPS | `tls internal` mode 2; same routing. |
| `deploy/.env.example` | Env template | Names + placeholder values only; `.env` gitignored. |
| `deploy/agent/team-compute-agent.service` | systemd | Normal user, never root, `Restart=on-failure`, `EnvironmentFile` for secrets. |
| `deploy/agent/com.teamcompute.agent.plist` | launchd | Per-user `RunAtLoad`, `KeepAlive` on unsuccessful exit, `EnvironmentVariables` for token. |
| `deploy/agent/WINDOWS.md` | Windows | Task Scheduler at Limited run level (not `sc.exe`/LocalSystem). |
| `docs/INSTALL.md` | Admin guide | Server install, token creation, worker enrollment, model load, troubleshooting (firewall, wrong URL, expired token, no llama-server). |
| `docs/CONTRIBUTOR.md` | Worker guide | What agent does/doesn't do, stop and remove. |
| `deploy/smoke.sh` | Smoke test | curl-only end-to-end checks, exits non-zero on failure, `EXPECT_WORKER` optional. |
| `Makefile` | Build | New `dist` target: cross-compile 5 platforms with `-s -w -X main.version=$(VERSION)`, `sha256` checksums. |
| `cmd/agent/main.go` | Agent entry | `-version` flag, `version` var (ldflags-injected), passes version to client. |
| `internal/agent/client.go` | Agent client | `SetVersion(version)`; heartbeat `AgentVersion` set from build version. |
| `internal/agent/runtime/procgroup_unix.go` | Process group (Unix) | `configureProcessGroup` (Setpgid), `interruptProcessGroup` (SIGINT), `killProcessGroup` (SIGKILL). |
| `internal/agent/runtime/procgroup_windows.go` | Process group (Windows) | No-ops; single-process kill. Keeps `supervisor.go` platform-neutral. |
| `internal/agent/runtime/supervisor.go` | Supervisor | Replaced inline `syscall.SysProcAttr{Setpgid}` / `syscall.Kill(-pid)` with the build-tagged helpers. |
| `internal/agent/runtime/supervisor_test.go` | Test | `//go:build !windows` guard (platform-specific file). |

---

## 4. Functions and methods explained

**`handleHealthz` (`internal/coordinator/healthz.go`)**
- Signature: `func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request)`
- Purpose: unauthenticated liveness probe for container orchestration / Caddy. Returns fixed `{"status":"ok"}`, `Content-Type: application/json`, `Cache-Control: no-store`, 200. No cookies, no data.
- Calls: invoked by Docker `HEALTHCHECK` (`/app/healthcheck`) and by Caddy health checks via `/api/healthz`.

**`requestIsHTTPS` (`internal/coordinator/server.go`)**
- Signature: `func requestIsHTTPS(r *http.Request) bool`
- Purpose: decides whether to set the session cookie `Secure`. Returns true if `r.TLS != nil` or `X-Forwarded-Proto` (first comma-separated value, case-insensitive, trimmed) equals `https`.
- Why: setting `Secure` on plain HTTP would make the cookie unusable; omitting it over TLS would let it travel on a downgraded connection.

**`configureProcessGroup` / `interruptProcessGroup` / `killProcessGroup` (`procgroup_unix.go`, `procgroup_windows.go`)**
- Purpose: platform-neutral process-group handling for the llama-server child. Unix uses `Setpgid` + `Kill(-pid)`; Windows no-ops + single-process `Kill`.
- Why: `supervisor.go` must compile on Windows where `syscall.SysProcAttr`/`Kill(-pid)` don't exist; build tags keep one file per platform.

**`dist` Makefile target (`Makefile`)**
- Loops over `PLATFORMS` (linux/amd64, linux/arm64, darwin/amd64, darwin/arm64, windows/amd64), sets `CGO_ENABLED=0 GOOS/GOARCH`, builds with `-trimpath -ldflags "-s -w -X main.version=$(VERSION)"`, writes `SHA256SUMS`.

---

## 5. Algorithms and logic

- **Cookie Secure decision**: boolean OR of `r.TLS != nil` and parsed `X-Forwarded-Proto == https`. Simple procedural logic; no formal algorithm.
- **Compose variable refusal**: `${VAR:?error}` makes Compose fail fast with a clear message if `POSTGRES_USER`, `POSTGRES_PASSWORD`, `POSTGRES_DB`, or `TC_ADMIN_PASSWORD` are unset/empty — preventing an insecure empty admin password.
- **Caddy `flush_interval -1`**: disables response buffering so SSE chat tokens arrive one-by-one (proven by timestamped smoke of 8 tokens over ~2 s).
- **Agent version injection**: `-ldflags "-X main.version=$(VERSION)"` sets a package-level `version` var at build time; the client includes it in every heartbeat `AgentVersion`.
- No graph/parallel/distributed algorithm in this task; straightforward procedural logic throughout.

---

## 6. Engineering decisions

| Decision | Why we chose it | Alternative | Trade-off |
|----------|----------------|-------------|-----------|
| distroless final for coordinator | Tiny (~31 MB), no shell/package manager → smaller attack surface | Alpine final | No `curl`/`wget` in-image → shipped a tiny `healthcheck` Go binary |
| Non-root `nonroot:nonroot` / `nextjs` | Least privilege; no secrets baked in | root | Must mount models at runtime; nothing else |
| `COORDINATOR_URL` build arg baked into Next manifest | Rewrite destination is fixed at build time; simplest correct fix for `localhost:9090` inside containers | Runtime env via middleware | Would need server-side proxy logic; build-time is simpler and already matches how Next builds rewrites |
| `${VAR:?error}` refusal | Fails fast on missing admin password | Start with empty password (warn) | Operators must create `.env` first; intentional security |
| Caddy `tls internal` for HTTPS mode | Zero external cert management | Bring your own certs | Workers/browsers must trust Caddy's local CA (documented) |
| Build tags for process groups | Keeps `supervisor.go` compiling on Windows | `#ifdef`-style runtime checks | Two small platform files; clear separation |
| Service files syntax-validated only | "Do not install service files on my machine" | Actually install systemd/plist | Respects the operator's machine; plist validated with `plutil -lint` |

---

## 7. Go concepts and patterns learned

- **Build tags** (`//go:build windows` / `!windows`): compile different implementations per platform. `procgroup_unix.go` uses `syscall.Setpgid`/`syscall.Kill(-pid)`; `procgroup_windows.go` no-ops and kills the single process. This keeps `supervisor.go` (shared) platform-neutral.
- **`-ldflags -X main.version=...`**: inject a package-level string at build time without editing source; used for the heartbeat `AgentVersion`.
- **`CGO_ENABLED=0`**: produces a fully static Go binary that runs on distroless (no glibc) and cross-compiles to all target OS/ARCH from one machine.
- **Multi-stage Docker builds**: separate build toolchain from runtime image; only the binary + tiny helper are copied.
- **Distroless `nonroot` user**: pre-created UID 65532; `USER nonroot:nonroot` runs the process unprivileged.
- **Compose `depends_on condition: service_healthy`**: startup ordering; coordinator won't start until Postgres passes `pg_isready`.
- **`${VAR:?error}`**: Compose variable interpolation that aborts with a message when a required var is missing/empty.

---

## 8. Testing explained

**Executed:**
- `go test -race -run 'Healthz|Cookie|Admin' ./internal/coordinator` → `ok` (healthz open route + Secure cookie table test pass).
- `go test -race ./internal/agent/runtime ./internal/agent` → both `ok` (build-tag change didn't break Unix/Linux path).
- `go build ./...` → `build-ok`; `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build` → `windows-build-ok` (proves Windows compiles after removing `syscall.Setpgid`).
- `make dist` → built all 5 binaries + `SHA256SUMS` (pasted below in §9).
- `docker compose config` → resolves; without `.env` refuses with `required variable ... is missing a value` (exit 1).
- `docker compose up -d --build` → all 4 services `healthy`; postgres/web publish nothing; caddy + coordinator published.
- curl login through Caddy: HTTP mode sets `HttpOnly; SameSite=Lax` (no `Secure`); HTTPS mode (`tls internal`) sets `Secure`. Both `HttpOnly`; `SameSite=Lax`.
- Token creation + real agent enrollment + `GET /v1/workers` shows the worker through Caddy.
- `docker compose down` (no `-v`) → same worker ID `wrk_926f8464009d` returns (Postgres named volume persists).
- SSE through Caddy: 8 fake-worker tokens timestamped ~250 ms apart over 2 s → proves `flush_interval -1`.
- `docker compose down -v` → no containers left; ports 8080/8443/9090 not listening; no test processes.
- `deploy/smoke.sh` → all 5 PASS, exit 0 (no worker enrolled).
- `plutil -lint deploy/agent/com.teamcompute.agent.plist` → `OK`.
- `go vet ./...`, `go test -race -count=3 ./...` → pass; `web npm run build` and `npm run lint` → pass.

**Not executed:** systemd unit (no `systemd-analyze` on macOS; unit is syntax-reviewed and `Restart=`/`User=`/`Group=`/`ExecStart=`/`EnvironmentFile=` grepped); launchd plist installed (syntax-validated with `plutil` only, per the "do not install" rule); Windows service actually run (no Windows machine; WINDOWS.md documents the Task Scheduler steps).

---

## 9. Execution walkthrough

**Real verified run (HTTP mode, pasted output):**

```
$ docker compose ps
caddy  Up 14 seconds (healthy)
coordinator Up 30 seconds (healthy)
postgres Up 5 minutes (healthy)
web Up 23 seconds (healthy)
```

```
$ curl -s http://127.0.0.1:8080/api/healthz
{"status":"ok"}   HTTP 200
```

Login through Caddy (HTTP → no Secure):

```
Set-Cookie: tc_session=...; Path=/; ... HttpOnly; SameSite=Lax
```

Login through Caddy HTTPS (`tls internal`):

```
set-cookie: tc_session=...; ... HttpOnly; Secure; SameSite=Lax
```

Create token, enroll real agent:

```
$ curl ... /v1/workers
wrk_926f8464009d stack-real online
```

Restart stack (`down`, `up` without `-v`):

```
wrk_926f8464009d stack-real online     # identical worker ID
```

SSE through Caddy (8 tokens, timestamps):

```
0.035s data: {"worker":"stack-fake"}
0.291s data: {...content:" from"}
...
1.798s data: {...content:" by"}
2.065s data: [DONE]
```

**make dist output** (file names, sizes, `file`, sha256):

```
-rwxr-xr-x  ... 7.1M node-agent-<ver>-darwin-amd64      Mach-O 64-bit executable x86_64
-rwxr-xr-x  ... 6.8M node-agent-<ver>-darwin-arm64      Mach-O 64-bit executable arm64
-rwxr-xr-x  ... 6.9M node-agent-<ver>-linux-amd64        ELF 64-bit LSB executable, x86-64, statically linked
-rwxr-xr-x  ... 6.4M node-agent-<ver>-linux-arm64        ELF 64-bit LSB executable, ARM aarch64, statically linked
-rwxr-xr-x  ... 7.2M node-agent-<ver>-windows-amd64.exe  PE32+ executable (console) x86-64, for MS Windows
```

`SHA256SUMS` contains one hex digest per binary (verified against the files).

**Failure scenario:** smoke.sh with `EXPECT_WORKER=1` against a stack with no enrolled worker fails at the `grep '"id":"wrk_'` check and exits non-zero — proving the script fails loudly when the stack isn't fully provisioned.

---

## 10. Important lessons

- `localhost:9090` inside a container refers to the container itself, not the host. The web `/api` rewrite must point at a sibling service name (`coordinator:9090`), configured at build time via `COORDINATOR_URL`.
- distroless images have no shell, so `curl`/`wget`-style HEALTHCHECK commands don't work; ship a tiny static `healthcheck` binary or use `CMD-SHELL` only if a shell exists.
- `syscall.Setpgid` and `syscall.Kill(-pid)` are Unix-only; build tags let one codebase compile on Windows without runtime `#ifdef`.
- `${VAR:?error}` is the Compose-native way to refuse to start with missing secrets — simpler than an entrypoint script.
- SSE streaming through a reverse proxy needs `flush_interval -1`; otherwise Caddy buffers and tokens arrive all at once (or stall).
- The agent's `-token` must never appear in `ExecStart` (visible in `ps`); use an `EnvironmentFile` mode 0600 instead.

---

## 11. Questions to test my understanding

1. Why does the coordinator image ship a separate `/app/healthcheck` binary instead of using `wget` in the HEALTHCHECK?
2. What happens if `TC_ADMIN_PASSWORD` is left empty in `deploy/.env`, and which Compose feature enforces it?
3. How does `flush_interval -1` in the Caddyfile affect SSE chat tokens, and how was it proven?
4. Why were build tags introduced for `procgroup_unix.go` / `procgroup_windows.go`, and what would break on Windows without them?
5. In HTTPS mode, what must a worker do to trust Caddy's certificate, and where is that documented?

---

## 12. Future considerations

- Necessary now: none for Phase 5A (complete; Phase 5B is roles/quotas/contributor controls and is out of scope).
- Potential improvements later: agent session persistence across restarts beyond `identity.json`; admin login rate limiting; worker `/specs` restriction; Caddy external-cert support in mode 2.
- Unnecessary complexity at this stage: Jenkins/CI/CD (explicitly deferred), multi-arch container images (single-arch per host is fine for the initial rollout).
