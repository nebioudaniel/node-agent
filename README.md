# node-agent — Team Compute Platform

A small distributed compute platform. Machines run a lightweight **agent** that
reports live hardware metrics to a central **coordinator**, and a **web**
dashboard shows the fleet in a browser.

**Current state:** Phase 2 complete (steps 2.1–2.5). Agents send real CPU/RAM
metrics, the coordinator derives worker status, admin login uses a bcrypt
password and session cookie, and the Next.js dashboard shows a live, label-
filterable worker table. Phase 3 (model registry, agent model store, runtime
supervisor) is in progress.

## Components

| Component | Path | Role |
|---|---|---|
| Agent | `cmd/agent`, `internal/agent`, `internal/metrics` | Collects specs and metrics, registers, sends heartbeats |
| Coordinator | `cmd/coordinator`, `internal/coordinator` | Registry, auth, join tokens, worker list, persistence |
| Dashboard | `web/` | Next.js UI: login, live table, label filter |
| Wire types | `internal/api` | JSON shared by agent and coordinator |

## Requirements

- Go 1.26 or newer (exact version in `go.mod`)
- Node.js 20+ and npm (for the dashboard)
- PostgreSQL 16+ and Docker (optional; without `DATABASE_URL` the coordinator
  uses in-memory storage)
- `make` (optional, but the commands below use it)

## Quick start

### 1. Coordinator

```sh
TC_ADMIN_PASSWORD='choose-something' make run-coordinator
```

Or run a built binary:

```sh
go build -o bin/ ./cmd/...
TC_ADMIN_PASSWORD='choose-something' ./bin/coordinator -addr :9090
```

Flags:

| Flag | Default | Meaning |
|---|---|---|
| `-addr` | `:9090` | Listen address |

Environment:

| Variable | Meaning |
|---|---|
| `TC_ADMIN_PASSWORD` | bcrypt-hashed at startup; empty disables admin login |
| `DATABASE_URL` | PostgreSQL DSN; empty means in-memory storage |

If `DATABASE_URL` is set, migrations in `migrations/` are applied automatically
at startup.

### 2. Create a join token

Admin endpoints use a session cookie, not a header:

```sh
curl -s -c /tmp/tc-cookies.txt -X POST localhost:9090/v1/admin/login \
  -H 'Content-Type: application/json' \
  -d '{"password":"choose-something"}'

curl -s -b /tmp/tc-cookies.txt -X POST localhost:9090/v1/join-tokens \
  -H 'Content-Type: application/json' \
  -d '{"ttl_seconds":3600,"max_uses":1,"labels":{"lab":"room-204"}}'
```

The response contains the plain token exactly once. Workers keep a saved
identity after the first registration, so a token is only needed once per
machine (or after the coordinator loses that worker).

### 3. Agent

```sh
./bin/agent -coordinator http://localhost:9090 -token '<join-token>'
```

Flags:

| Flag | Default | Meaning |
|---|---|---|
| `-coordinator` | (empty) | Coordinator URL; empty runs standalone |
| `-token` | (empty) | Join token for the first registration |
| `-data-dir` | user config dir | Where `identity.json` is stored |
| `-listen` | `127.0.0.1:8080` | Agent HTTP address (`/health`, `/specs`) |
| `-name` | (empty) | Override the reported hostname |

The agent samples CPU/RAM/disk every 2 seconds and heartbeats every ~5 seconds.
It backs off with jitter when the coordinator is down and re-registers if the
coordinator no longer knows its identity.

### 4. Dashboard

```sh
make web-install   # first time only
make web-dev
```

Open <http://localhost:3000> and sign in with `TC_ADMIN_PASSWORD`. The table
refreshes every 3 seconds, filters by label, and colours status:

| Status | Meaning |
|---|---|
| `pending` | Registered, no heartbeat yet (grey) |
| `online` | Heartbeat within 15s (green) |
| `stale` | No heartbeat for 15–45s (amber) |
| `offline` | No heartbeat for 45s+ (red) |

Status is derived from `last_seen` on every read; it is not stored in Postgres.

## HTTP API (summary)

| Method | Path | Auth | Purpose |
|---|---|---|---|
| `POST` | `/v1/workers/register` | join token | Create a worker identity |
| `POST` | `/v1/workers/{id}/heartbeat` | worker Bearer secret | Liveness + metrics |
| `GET` | `/v1/workers` | admin cookie | List workers |
| `POST` | `/v1/join-tokens` | admin cookie | Create a join token |
| `POST` | `/v1/admin/login` | password body | Start an admin session |
| `POST` | `/v1/models` | admin cookie | Register model metadata (file must exist with the declared size) |
| `GET` | `/v1/models` | admin cookie or worker Bearer | List registered models |
| `GET` | `/v1/models/{name}/download` | worker Bearer | Download a model file (supports `Range` and `HEAD`) |
| `GET` | `/health` (agent) | none | Agent liveness |
| `GET` | `/specs` (agent) | none | Agent hardware specs |

### Model files

The coordinator serves model files from a directory chosen by `-models-dir` or
`TC_MODELS_DIR` (default `./models`). The database stores metadata only, never
the file. Register a model whose file is already present:

```sh
sha=$(shasum -a 256 ./models/tiny.gguf | awk '{print $1}')
size=$(stat -f%z ./models/tiny.gguf)
curl -s -b /tmp/tc-cookies.txt -X POST localhost:9090/v1/models \
  -H 'Content-Type: application/json' \
  -d "{\"name\":\"tiny\",\"file\":\"tiny.gguf\",\"sha256\":\"$sha\",\"size_bytes\":$size,\"min_ram_bytes\":1000000000,\"context\":4096}"
```

File names must be bare (no `/`, `\`, or `..`); anything else is rejected with
400. Downloads use `http.ServeContent`, so `Range: bytes=0-99` returns `206`.

## Development

```sh
make build        # compile both binaries into bin/
make test         # go test -race ./...
make vet          # go vet ./...
make web-lint     # eslint
make web-build    # next build
```

CI (GitHub Actions) runs `go vet ./...` and `go test -race ./...` on every push
and pull request. Logs use `log/slog` (text to stderr).

## Repository layout

```
cmd/
  agent/                 agent entry point
  coordinator/           coordinator entry point
internal/
  api/                   JSON wire types (Heartbeat, register, ...)
  agent/                 identity, backoff, register + heartbeat loop
  metrics/               gopsutil sampler (CPU, RAM, disk)
  specs/                 hardware spec collection
  server/                agent HTTP handler (/health, /specs)
  coordinator/           HTTP handlers, admin auth, join tokens
  coordinator/registry/  in-memory workers, derived status, sweeper
  coordinator/store/     PostgreSQL persistence
migrations/              goose SQL migrations (embedded)
web/                     Next.js dashboard
docs/with-tasks-explained/  one educational doc per task
.github/workflows/ci.yml CI pipeline
Makefile                 build, test, vet, run, web commands
```

## Security notes

- Worker secrets and join tokens are stored only as SHA-256 hashes.
- The admin password is stored only as a bcrypt hash; sessions are random
  32-byte ids in an HttpOnly, SameSite=Lax cookie.
- Cookies are not marked `Secure` yet because local development uses plain
  HTTP. Add TLS and `Secure` before exposing the coordinator.
- The agent's `/specs` endpoint is unauthenticated; bind it to localhost unless
  you trust the network.
