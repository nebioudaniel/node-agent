# Task 006 — Identity: load/save/delete (Step 1.6)

## 1. Task overview

**Task name and ID:** task-006-identity (project Step 1.6)

**Problem being solved:** The agent must remember who it is across restarts so it does not re-register every time. Step 1.6 stores a worker's ID and secret in a small JSON file (`identity.json`) in a data directory. On startup the agent loads it; if the file is missing (first run or forgotten identity) the agent registers and saves a new one. Deleting the file is how the agent "forgets" a revoked identity. The file must be written atomically and with restrictive permissions so the secret never leaks via a partial write or world-readable file.

**Goal:** Implement `LoadIdentity`, `SaveIdentity`, and `DeleteIdentity` in `internal/agent` with atomic write (temp + rename), mode `0600` file / `0700` dir, missing-file sentinel `ErrNoIdentity`, and idempotent delete.

**Why this task is necessary in the overall project:** Step 1.8's `Run` depends on `LoadIdentity`/`SaveIdentity`/`DeleteIdentity` to persist and recover worker identity. Without it the agent re-registers on every restart and cannot recover from a revoked identity.

**Previous task or dependency:** Step 1.7 `Backoff` (task-005). Step 1.6 was scaffolded offline; implemented here.

## 2. Architecture and workflow

```mermaid
flowchart TD
    A[Agent start] --> B[LoadIdentity dir]
    B -->|missing| C[Register + SaveIdentity]
    B -->|corrupt| D[error, not ErrNoIdentity]
    B -->|ok| E[use identity]
    C --> F[dir/identity.json mode 0600]
    G[DeleteIdentity] --> H[remove file; missing is nil]
```

Identity lives in `dir/identity.json` as JSON `{"worker_id":..., "secret":...}`. `SaveIdentity` creates `dir` with `0700`, writes to a temp file in the same directory, chmods it to `0600`, closes, then `os.Rename`s it into place. `DeleteIdentity` removes the file and treats a missing file as success.

## 3. Files changed

| File | Responsibility | What changed |
|---|---|---|
| `internal/agent/identity.go` | `Identity`, `ErrNoIdentity`, `LoadIdentity`, `SaveIdentity`, `DeleteIdentity`, `identityFilePath` | Implemented all three functions (were TODO). |
| `docs/with-tasks-explained/task-006-identity.md` | This doc | Created. |
| `docs/with-tasks-explained/README.md` | Index | task-006 added. |

## 4. Functions and methods explained

### `func LoadIdentity(dir string) (*Identity, error)`

- **Purpose:** Read and parse `dir/identity.json`.
- **Inputs:** `dir` data directory.
- **Outputs:** `*Identity` on success; `ErrNoIdentity` if file missing; other error on read/parse failure.
- **Steps:** build path; `os.ReadFile`; missing → `ErrNoIdentity`; other read error → err; `json.Unmarshal`; parse error → err; return `&id, nil`.
- **Errors:** distinguishes missing vs corrupt.
- **Who calls it:** `Client.Run` (and tests).
- **Next:** caller uses identity or registers.

### `func SaveIdentity(dir string, id Identity) error`

- **Purpose:** Atomically persist identity with restrictive modes.
- **Steps:** `os.MkdirAll(dir, 0700)`; marshal JSON; `os.CreateTemp(dir, "tmp-*")`; write; `Chmod(0600)`; close; `os.Rename` to final path. On any error remove temp file.
- **Errors:** returns first error encountered.
- **Who calls it:** `Client.Register` after successful registration.

### `func DeleteIdentity(dir string) error`

- **Purpose:** Remove identity file.
- **Steps:** `os.Remove`; missing → nil; other error → err.
- **Who calls it:** `Client.Run` on auth failure.

### `func identityFilePath(dir string) string`

- Returns `filepath.Join(dir, "identity.json")`.

## 5. Algorithms and logic

No formal algorithm; straightforward procedural file I/O. Atomic write uses temp + rename on the same filesystem so a crash mid-write leaves the previous (or no) file intact. Modes are set on creation (`MkdirAll` for dir, `Chmod` for file) because `MkdirAll` does not change perms of an existing directory.

## 6. Engineering decisions

| Decision | Why | Alternative | Trade-off |
|---|---|---|---|
| Temp file + rename | Atomic replacement; no partial file on crash | Direct write | Extra file briefly; must clean up |
| Same directory for temp | `os.Rename` atomic only on same filesystem | System temp dir | Rename could cross filesystem and copy |
| `0700` dir / `0600` file | Secret not world-readable | `0755`/`0644` | Only owner can access |
| `ErrNoIdentity` sentinel | First-run detection without string matching | Generic error | Callers use `errors.Is` |
| Missing vs corrupt distinction | Missing = register; corrupt = bug/tampering | Same error | Extra branch in caller |
| Idempotent delete | Safe "forget identity" twice | Error on missing | Simpler caller |

## 7. Go concepts and patterns learned

- `os.ReadFile`, `os.WriteFile` (not used directly for final), `os.Stat`, `os.IsNotExist`.
- `json.Marshal`/`json.Unmarshal` with struct tags.
- `os.MkdirAll` creates parents; no-op on existing dir (keeps old perms).
- `os.CreateTemp` + `os.Rename` atomic write; `os.Chmod`.
- Sentinel errors and `errors.Is`.
- Pointers (`*Identity`) allow nil on error.
- Deferred cleanup of temp file on error paths.

## 8. Testing explained

Tests in `internal/agent/identity_test.go`: round trip, file mode 0600, dir mode 0700 (non-existent subdir), missing → `ErrNoIdentity`, corrupt JSON → non-`ErrNoIdentity`, overwrite, no leftover `.tmp`, delete idempotent.

Commands run:
```
go vet ./...
go test -race ./internal/agent -run TestIdentity -v
go test -race ./...
```
Result: all `TestIdentity*` PASS; all packages PASS.

## 9. Execution walkthrough

`SaveIdentity("/tmp/data", Identity{WorkerID:"w", Secret:"s"})`: MkdirAll creates `/tmp/data` mode 0700; marshals `{"worker_id":"w","secret":"s"}`; creates `tmp-...`; writes; chmod 0600; closes; renames to `identity.json`. `LoadIdentity` reads and unmarshals. `DeleteIdentity` removes it; second call returns nil.

## 10. Important lessons

- Atomic writes protect against partial files on crash.
- Restrictive modes protect secrets on multi-user systems.
- Distinguish missing from corrupt identity for correct recovery.
- Idempotent deletes simplify callers.

## 11. Questions to test my understanding

1. Why write to a temp file and rename instead of writing directly?
2. Why `MkdirAll(dir, 0700)` and why must the dir not exist before the test?
3. Why `0600` for the file and `0700` for the dir?
4. Why distinguish missing file (`ErrNoIdentity`) from corrupt JSON?
5. Why is `DeleteIdentity` safe to call twice?

## 12. Future considerations

- Necessary now: none beyond current.
- Potential improvements later: fsync for durability; rename with retry on Windows; permission verification.
- Unnecessary complexity at this stage: encryption of secret at rest; keychain integration.