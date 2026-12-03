# Task 018 — Model Registry and Download (Step 3.1)

## 1. Task overview

- **Task ID:** `task-018`
- **Project step:** Phase 3, Step 3.1
- **Problem being solved:** Before agents can run a model, the coordinator must
  know which models exist, where their files are, how big they are, and how much
  RAM/context they need. There was no such registry and no way to download a
  file.
- **Goal:**
  - Add a `models` table and an in-memory fallback.
  - Let an admin register model metadata, but only if the file already exists in
    the models directory with exactly the declared size.
  - Let an admin or an authenticated worker list models.
  - Let an authenticated worker download a model file, including `Range` and
    `HEAD` requests.
  - Reject path traversal in file names.
- **Why it is necessary in the overall project:** A compute platform must be
  able to distribute the model a job needs. This step is the distribution
  primitive; Step 3.2 adds the agent-side downloader that consumes it, and Step
  3.3 starts the model with `llama-server`.
- **Previous task or dependency:** task-017 (housekeeping, clean schema and
  docs), task-009 (worker Bearer-secret auth).

## 2. Architecture and workflow

```mermaid
flowchart TD
    Admin[Admin] -->|POST /v1/models + cookie| Add[handleAddModel]
    Add --> Svc[ModelService.Add]
    Svc --> Valid{file name safe?}
    Valid -->|no| E400[400]
    Valid -->|yes| Stat[os.Stat models-dir/file]
    Stat -->|missing| E400
    Stat -->|size != size_bytes| E400
    Stat -->|ok| Store[(ModelStore: Postgres or memory)]
    Agent[Worker agent] -->|GET /v1/models + Bearer| List[handleListModels]
    Admin -->|GET /v1/models + cookie| List
    List --> Store
    Agent -->|GET /v1/models/name/download + Bearer| DL[handleDownloadModel]
    DL --> Store
    DL --> Open[open file in models dir]
    Open --> Serve[http.ServeContent: Range, HEAD, Content-Length]
```

Authentication matrix:

| Endpoint | Admin cookie | Worker Bearer | Anonymous |
|---|---|---|---|
| `POST /v1/models` | allowed | 401 | 401 |
| `GET /v1/models` | allowed | allowed | 401 |
| `GET /v1/models/{name}/download` | 401 | allowed | 401 |

## 3. Files changed

| File | Responsibility | What changed |
|---|---|---|
| `migrations/003_models.sql` | New goose migration | Creates `models(name, file, sha256, size_bytes, min_ram_bytes, context)`. |
| `internal/coordinator/store/models.go` | Model metadata contract + fallback | `Model`, `ModelStore`, `ErrModelNotFound`, and `MemoryModelStore`. |
| `internal/coordinator/store/store.go` | Durable contract | `Store` now embeds `ModelStore`. |
| `internal/coordinator/store/postgres.go` | PostgreSQL implementation | `AddModel`, `GetModel`, `ListModels`. |
| `internal/coordinator/store/postgres_test.go` | Store tests | Truncate `models` too; `TestPostgresModels` round-trip/upsert/not-found. |
| `internal/coordinator/registry/registry.go` | Worker auth | `FindBySecret` looks up a worker by Bearer secret in constant time. |
| `internal/coordinator/models.go` | Model service | `ModelService` with `Add`, `List`, `Get`, `Open`, and `validateModelFile`. |
| `internal/coordinator/server.go` | HTTP layer | `models` dependency, `NewHandlerWithModels`, three routes, two auth middlewares, three handlers. |
| `internal/coordinator/models_test.go` | Handler tests | Validation, auth, list, full/HEAD/Range download, 404. |
| `cmd/coordinator/main.go` | Wiring | `-models-dir` flag, `TC_MODELS_DIR` default, model store selection, handler construction. |
| `README.md` | User docs | Model endpoints and a registration example. |
| `docs/with-tasks-explained/task-018-model-registry.md` | This document | Created. |
| `docs/with-tasks-explained/README.md` | Index | Added task 018. |

No model file is committed. `.gitignore` already ignores `*.gguf` and `models/`.

## 4. Functions and methods explained

### `store.Model` and `store.ModelStore`

```go
type Model struct {
    Name, File, SHA256 string
    SizeBytes, MinRAMBytes int64
    Context int
}

type ModelStore interface {
    AddModel(ctx context.Context, m Model) error
    GetModel(ctx context.Context, name string) (Model, error)
    ListModels(ctx context.Context) ([]Model, error)
}
```

`File` is a bare file name, never a path. The JSON tags match the wire format
so handlers can encode a `Model` directly.

### `MemoryModelStore`

Implements `ModelStore` with a `sync.RWMutex` and `map[string]Model`. It is used
when `DATABASE_URL` is unset. `ListModels` sorts by name so responses are
stable. `GetModel` returns `ErrModelNotFound` for a missing key.

### `Postgres.AddModel / GetModel / ListModels`

- `AddModel` uses `INSERT ... ON CONFLICT (name) DO UPDATE`, so re-registering a
  name updates its metadata.
- `GetModel` uses `QueryRow`; `pgx.ErrNoRows` maps to `ErrModelNotFound`.
- `ListModels` returns a non-nil slice and checks `rows.Err()` after iteration.

### `Registry.FindBySecret`

```go
func (r *Registry) FindBySecret(secret string) (id string, ok bool)
```

The model endpoints have no worker id in the path, so they cannot use the
existing `{id}` + `CheckSecret` flow. `FindBySecret` hashes the presented secret
once and compares it against every worker's stored hash with
`subtle.ConstantTimeCompare`. It never short-circuits, so timing does not reveal
which worker matched.

### `ModelService.Add`

1. Trim name/file/sha and reject empty name or sha.
2. Reject negative sizes.
3. `validateModelFile(file)` — path traversal defence.
4. `os.Stat(filepath.Join(dir, file))` — missing file or directory → 400.
5. Compare `info.Size()` with `size_bytes` — mismatch → 400.
6. `store.AddModel` — persistence errors → 500.

The order matters: validation happens before any filesystem access, so a
malicious `file` value is never joined into a path.

### `validateModelFile`

Rejects empty names, absolute paths, `/`, `\`, any `..` substring, `.`, and any
value where `filepath.Base(name) != name`. This is intentionally strict: a model
file is a bare name in one flat directory.

### `ModelService.Open`

Validates `mod.File` again before opening. This defends against a tampered
database row that somehow contains a separator. Returns the open file and its
`os.FileInfo` so the handler can pass the modification time to
`http.ServeContent`.

### `requireAdminOrWorker` and `requireWorkerSecret`

`requireAdminOrWorker` accepts a valid admin session cookie first, then a worker
Bearer secret. `requireWorkerSecret` accepts only the Bearer secret. Both return
a generic `401` on failure.

### Handlers

- `handleAddModel` decodes `{name,file,sha256,size_bytes,min_ram_bytes,context}`,
  calls `Add`, maps `ErrInvalidModel` to 400 and other errors to 500, and returns
  the stored metadata with 201.
- `handleListModels` returns `[]` (never `null`) when empty.
- `handleDownloadModel` looks up the model (`404` when unknown), opens the file,
  and calls `http.ServeContent(w, r, info.Name(), info.ModTime(), f)`.

## 5. Algorithms and logic

### Path traversal defence

Threat: a client sends `file: "../../etc/passwd"` and the coordinator serves or
stats a file outside the models directory.

Defence in depth:

1. Reject `..`, separators, absolute paths, and non-bare names at registration.
2. Re-validate the stored name at download time.
3. Join only a validated bare name to the models directory.

This is O(len(name)) and uses no filesystem access for a rejected name.

### Size verification

`os.Stat` returns the real size. Comparing it with the client-declared
`size_bytes` prevents a registration that would later cause a truncated or
mismatched download. It is a single syscall plus an integer comparison.

### HTTP Range serving

`http.ServeContent` implements the HTTP range algorithm: it parses `Range`,
returns `206` with `Content-Range`, returns `200` for a full request, sets
`Content-Length`, sets `Accept-Ranges: bytes`, and handles `HEAD`. We do not
reimplement any of it; the standard library is the correct tool.

### Complexity

- Add: O(1) DB write plus one `stat`.
- List: O(n log n) in memory (sort), O(n) from Postgres (`ORDER BY`).
- Download: O(bytes transferred); `ServeContent` seeks to the range start.

## 6. Engineering decisions

| Decision | Why we chose it | Alternative | Trade-off |
|---|---|---|---|
| Store metadata in the DB, files on disk | Databases are bad at gigabytes; filesystems are good at them. | Store blobs in Postgres. | Two things to keep in sync; size check at registration. |
| Verify size at registration | Catch a wrong path or partial copy immediately. | Verify only at download. | A file that changes after registration is not re-checked. |
| Reject `..` anywhere, not just as a path segment | Simpler and stricter; model file names never need `..`. | Parse path segments precisely. | Rejects a harmless name like `model..gguf`. |
| `http.ServeContent` | Range/HEAD/Content-Length are subtle; the stdlib is tested. | Hand-rolled range parser. | Must provide an `io.ReadSeeker` and mod time. |
| `FindBySecret` scans all workers | There is no index from secret to worker id; the fleet is small. | Add a secret→id map in the registry. | O(n) per authenticated model request. Constant-time compare keeps it safe. |
| `Store` embeds `ModelStore` | One durable contract for Postgres; the memory fallback only implements what it needs. | A totally separate model persistence package. | `Store` is broader; fakes of `Store` would need model methods (none exist). |
| Default `NewHandler` uses a memory model store | 15 existing tests keep compiling unchanged. | Force every test to pass a model store. | Production must remember to call `NewHandlerWithModels`. |

## 7. Go concepts and patterns learned

- **Interface embedding:** `type Store interface { ModelStore; ... }` composes
  the model contract into the durable contract without repeating methods.
- **Small interfaces at the consumer:** the handler depends on `ModelStore`
  behavior, not on pgx.
- **`http.ServeContent` and `io.ReadSeeker`:** `*os.File` implements
  `io.ReadSeeker`, which is exactly what range serving needs.
- **`errors.Is` / `errors.As`:** map domain errors (`ErrInvalidModel`,
  `ErrModelNotFound`, `os.ErrNotExist`) to HTTP status codes without string
  matching.
- **Constant-time comparison:** `subtle.ConstantTimeCompare` avoids leaking
  secret matches through timing.
- **Go 1.22 routing:** `GET /v1/models/{name}/download` binds `{name}` to
  `r.PathValue("name")`.
- **Functional seams for tests:** `httptest` + a temp directory exercise real
  file serving without a model or llama-server.

## 8. Testing explained

### Unit tests (`internal/coordinator/models_test.go`)

| Test | Proves |
|---|---|
| `TestAddModelAndList` | 201 with metadata; list works with admin and worker auth; anonymous list is 401. |
| `TestAddModelValidation` | Size mismatch, missing file, `../`, nested path, backslash, `..`, absolute path, missing sha, missing name all return 400. |
| `TestAddModelRequiresAdmin` | A worker secret and no auth cannot register a model. |
| `TestDownloadModel` | Full body matches; `Content-Length: 1000`; `Accept-Ranges: bytes`; HEAD has no body; `Range: bytes=0-99` → 206, 100 bytes, correct `Content-Range`; unknown → 404; anonymous/admin-only → 401. |

### Postgres integration (`TestPostgresModels`)

Round-trips all fields, proves upsert by name, and maps a missing row to
`ErrModelNotFound`. Runs only when `TC_TEST_DB` is set.

### Commands and real results

```text
$ go vet ./...
VET_EXIT=0
$ go test -race -count=1 ./internal/coordinator/...
ok  	node-agent/internal/coordinator	15.927s
ok  	node-agent/internal/coordinator/registry	7.728s
ok  	node-agent/internal/coordinator/store	3.153s
TEST_EXIT=0
```

```text
$ TC_TEST_DB='postgres://postgres:dev@127.0.0.1:55432/tc_step0_test?sslmode=disable' \
    go test -race -count=1 -v ./internal/coordinator/store
2026/12/03 11:21:19 OK   003_models.sql (46.16ms)
2026/12/03 11:21:19 goose: successfully migrated database to version: 3
--- PASS: TestPostgresSaveLoadAndTouchLastSeen (0.22s)
--- PASS: TestPostgresTokenConsumeRules (0.35s)
--- PASS: TestPostgresConcurrentConsumeHonorsMaxUses (0.56s)
--- PASS: TestPostgresStoresNoPlainSecrets (0.34s)
--- PASS: TestPostgresModels (0.15s)
PASS
```

### Manual run (real coordinator, dummy 1000-byte file)

```text
dummy file size=1000 sha=72c126543d0a308d555a9462465dd98e98a552da44b680769af1fe6970b6aa68
POST /v1/models (admin)            -> HTTP 201
POST /v1/models size mismatch      -> HTTP 400  (on disk 1000, declared 1001)
POST /v1/models path traversal     -> HTTP 400  (file must not contain path separators)
GET  /v1/models (admin)            -> 1 model
GET  /v1/models (worker)           -> 1 model
GET  /v1/models (no auth)          -> HTTP 401
download full (worker)             -> HTTP 200 bytes=1000, same sha
HEAD                               -> HTTP 200, Accept-Ranges: bytes, Content-Length: 1000
Range bytes=0-99                   -> HTTP 206 bytes=100
download no auth                   -> HTTP 401
unknown model                      -> HTTP 404
```

The dummy file was created in a temp directory and deleted afterwards; no model
file was committed or left in the repo.

## 9. Execution walkthrough

1. Admin logs in and registers `demo` with `file=demo.gguf`, size 1000.
2. `ModelService.Add` validates the bare name, stats
   `<models-dir>/demo.gguf`, sees 1000 bytes, and writes the row.
3. An agent lists models with its Bearer secret; `FindBySecret` finds the worker
   and the handler returns the JSON array.
4. The agent requests `/v1/models/demo/download`.
5. The handler loads metadata, opens the file, and `ServeContent` writes the
   bytes. A resumed download can send `Range: bytes=500-` and receive `206`.
6. If the file was deleted from disk, `Open` returns `os.ErrNotExist` and the
   handler returns 404.

## 10. Important lessons

- Never construct a filesystem path from untrusted input without validating the
  exact allowed shape first.
- Databases store metadata; filesystems store bytes. Keep the boundary clear.
- `http.ServeContent` is the right default for file downloads: it already
  implements the range/HEAD rules that are easy to get wrong.
- Auth middleware should express the real policy per route, not one global rule.
- An interface embedding another keeps a single durable contract while still
  allowing a smaller in-memory fallback.

## 11. Questions to test my understanding

1. Why is the size checked at registration instead of only when the file is
   downloaded?
2. What exactly makes `"../demo.gguf"` safe to reject before `os.Stat`?
3. Why can `GET /v1/models` accept a worker secret while
   `GET /v1/models/{name}/download` does not accept an admin cookie?
4. What does `http.ServeContent` do differently for `HEAD` and for
   `Range: bytes=0-99`?
5. Why does `FindBySecret` compare every worker instead of returning on the
   first match?

## 12. Future considerations

- **Necessary now:** Step 3.2 consumes these endpoints to download and verify
  files on the agent.
- **Later:** content-addressable storage (deduplicate identical files), model
  deletion/GC, checksum verification on the server at registration, and
  per-model access control.
- **Unnecessary at this stage:** streaming from object storage, multi-coordinator
  model replication, and a database index on anything other than `name`.
