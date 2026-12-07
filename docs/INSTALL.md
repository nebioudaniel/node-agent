# Install and run the Team Compute Platform

This guide is for the person running the **server** (coordinator + web UI) and
for the person enrolling a **worker PC** (agent + llama-server).

Two network modes:

| Mode | UI | Agents connect to | TLS |
|---|---|---|---|
| 1. Trusted LAN (default) | `http://SERVER:8080` | `http://SERVER:9090` | No |
| 2. HTTPS with Caddy local CA | `https://SERVER` | `https://SERVER` | Yes |

Postgres is never published on the host in either mode.

---

## 1. Server install (Docker Compose)

Requirements: Docker with Compose v2. Nothing else needs to be installed on the
server.

```sh
cd deploy
cp .env.example .env
```

Edit `deploy/.env`:

- `POSTGRES_*` — database credentials (any strong values).
- `TC_ADMIN_PASSWORD` — the UI/API admin password. Compose refuses to start if
  it is empty.
- `TC_PUBLIC_URL` — the URL **workers** use to download models. This must be
  the server's LAN address, not `localhost`, when workers are remote.
- `TC_COORDINATOR_BIND` / `TC_COORDINATOR_PORT` — `0.0.0.0:9090` in mode 1.

Find the server's LAN IP:

```sh
# macOS
ipconfig getifaddr en0
# Linux
hostname -I
# Windows
ipconfig
```

Then start the stack:

```sh
docker compose up -d --build
docker compose ps
```

All four services should become `healthy`. The UI is at
`http://SERVER:8080`.

### HTTPS mode (optional)

```sh
TC_SITE_ADDR=https://192.168.1.50 \
TC_SITE_PORT=443 \
TC_SITE_INTERNAL_PORT=443 \
TC_COORDINATOR_BIND=127.0.0.1 \
CADDYFILE=Caddyfile.https \
docker compose up -d --force-recreate caddy
```

Put those values in `deploy/.env` to make them permanent. Workers then use
`https://192.168.1.50`.

Caddy's local CA is not trusted by other devices by default. Export its root
certificate from the server:

```sh
docker compose cp caddy:/data/caddy/pki/authorities/local/root.crt ./caddy-root.crt
```

On every worker and browser machine either import `caddy-root.crt` into the OS
trust store, or (for the Go agent only) start it with
`SSL_CERT_FILE=/path/to/caddy-root.crt`. Browsers show a warning until the root
is trusted. See `Caddyfile.https` for the exact comments.

---

## 2. Create a join token

Log in to the UI at `http://SERVER:8080` and create a token, or use curl:

```sh
curl -c admin.jar -X POST http://SERVER:8080/api/v1/admin/login \
  -H 'Content-Type: application/json' \
  -d '{"password":"YOUR_ADMIN_PASSWORD"}'

curl -b admin.jar -X POST http://SERVER:8080/api/v1/join-tokens \
  -H 'Content-Type: application/json' \
  -d '{"ttl_seconds":86400,"max_uses":5}'
```

The response contains `"token"`. Treat it like a password: anyone with a valid
token can enroll a worker until it expires or its uses are exhausted.

---

## 3. Enroll a worker PC

Build the binaries on the server (or any Go machine):

```sh
make dist
```

Copy the matching file from `dist/` to the worker (for example
`node-agent-<version>-linux-amd64` or `node-agent-<version>-windows-amd64.exe`).

The agent also needs a `llama-server` binary on the worker. Put its absolute
path in `-llama-server`.

### Linux / macOS, foreground

```sh
TC_COORDINATOR=http://SERVER:9090 \
TC_TOKEN='<join token>' \
./node-agent-<version>-<os>-<arch> \
  -data-dir "$HOME/.config/team-compute-agent" \
  -llama-server /absolute/path/to/llama-server
```

The first registration writes `identity.json` into the data directory. From
then on the token is not needed again; keep the data directory to keep the same
worker ID.

### Run it as a service

- **Linux:** copy `deploy/agent/team-compute-agent.service` to
  `/etc/systemd/system/`, replace `YOUR_USER`, create
  `~/.config/team-compute-agent/agent.env` with `TC_COORDINATOR` and `TC_TOKEN`
  (mode 0600), then:
  ```sh
  sudo systemctl daemon-reload
  sudo systemctl enable --now team-compute-agent
  ```
- **macOS:** copy `deploy/agent/com.teamcompute.agent.plist` to
  `~/Library/LaunchAgents/`, replace `YOUR_USER`, put `TC_COORDINATOR` and
  `TC_TOKEN` in its environment block, `chmod 600` it, then:
  ```sh
  launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.teamcompute.agent.plist
  ```
- **Windows:** follow `deploy/agent/WINDOWS.md`. Use Task Scheduler at
  "Limited" run level, not `sc.exe` (which runs as LocalSystem).

All three run as a **normal user, never root**.

---

## 4. Load a model on a worker

1. Copy the `.gguf` file into the coordinator's models volume:

   ```sh
   cd deploy
   docker compose cp /path/to/model.gguf coordinator:/models/model.gguf
   ```

2. Compute its size and hash on the server:

   ```sh
   shasum -a 256 /path/to/model.gguf   # or sha256sum on Linux
   stat -f%z /path/to/model.gguf       # Linux: stat -c%s
   ```

3. Register the model (admin login first, as in section 2):

   ```sh
   curl -b admin.jar -X POST http://SERVER:8080/api/v1/models \
     -H 'Content-Type: application/json' \
     -d '{"name":"qwen","file":"model.gguf","sha256":"<hash>","size_bytes":<bytes>,"min_ram_bytes":1000000000,"context":2048}'
   ```

4. Tell a worker to load it (get the worker id from the UI or
   `GET /api/v1/workers`):

   ```sh
   curl -b admin.jar -X POST http://SERVER:8080/api/v1/workers/<worker-id>/models \
     -H 'Content-Type: application/json' -d '{"name":"qwen"}'
   ```

The agent downloads the file from `TC_PUBLIC_URL`, verifies the SHA-256, and
starts `llama-server` on `127.0.0.1` on a random port. Loading takes a few
seconds to minutes depending on the model and disk.

---

## 5. Troubleshooting

### The worker never appears / cannot connect

- **Firewall:** mode 1 needs inbound TCP **9090** (agents) and **8080** (UI).
  macOS: allow Docker in *System Settings → Network → Firewall*. Linux:
  `sudo ufw allow 9090/tcp` and `sudo ufw allow 8080/tcp`. Windows: allow the
  ports in Defender Firewall.
- **Wrong URL:** the agent must use an address reachable **from the worker**.
  `127.0.0.1` or `localhost` means "this worker", not the server. Mode 1 uses
  `http://SERVER:9090`; mode 2 uses `https://SERVER` and must go through Caddy.
- Check from the worker: `curl http://SERVER:9090/healthz` should return
  `{"status":"ok"}`.

### "invalid join token" / 401 when registering

The token is wrong, expired, or out of uses. Create a new one. If the worker
already has an `identity.json`, it does not register again; remove the data
directory (or just `identity.json`) to force a fresh enrollment with the new
token.

### Model load fails: "no such file" / "exec: llama-server"

`llama-server` is not installed on the worker or `-llama-server` points to the
wrong path. Use an absolute path and test it by hand:
`/path/to/llama-server --version`. On macOS, a downloaded binary may be
quarantined: `xattr -d com.apple.quarantine /path/to/llama-server`.

### Model load fails: SHA-256 or size mismatch

The file in the coordinator models volume is not the file that was registered.
Re-copy it and register the actual size/hash.

### HTTPS mode: `x509: certificate signed by unknown authority`

The worker does not trust Caddy's local CA. Install `caddy-root.crt` in its
trust store, or start the agent with `SSL_CERT_FILE=/path/to/caddy-root.crt`.

### Reset everything

`docker compose down -v` deletes the database and the models volume. Keep `-v`
off if you only want to restart containers.
