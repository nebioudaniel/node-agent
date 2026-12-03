# Task 019 — Agent Model Store (Step 3.2)

## 1. Task overview

- **Task ID:** `task-019`
- **Project step:** Phase 3, Step 3.2
- **Problem being solved:** The coordinator can serve model files (Step 3.1),
  but an agent has no way to fetch one safely. A plain `http.Get` would restart
  from zero on every failure, leave half-written files where `llama-server`
  could see them, and trust the network without checking the bytes.
- **Goal:**
  - Download a model to `dest+".part"`, resuming with a `Range` request when a
    partial file already exists.
  - Rename to `dest` only after a complete transfer.
  - Handle a server that ignores `Range` and returns `200`.
  - Verify SHA-256 by streaming, not by loading the file into memory.
  - Turn "do I have a valid model?" into one call: `Store.Ensure`.
- **Why it is necessary in the overall project:** Step 3.3 starts
  `llama-server` on a model path. That path must exist and be correct before the
  process is launched. This task is the bridge between "a model is registered
  centrally" and "this machine can load it".
- **Previous task or dependency:** task-018 (model registry and download
  endpoint).

## 2. Architecture and workflow

```mermaid
flowchart TD
    Ensure[Store.Ensure] --> Name{file name safe?}
    Name -->|no| Err[error]
    Name -->|yes| Exists{local file exists?}
    Exists -->|yes| Verify[VerifySHA256]
    Verify -->|ok| Return[return path, no network]
    Verify -->|mismatch| Remove[file removed]
    Remove --> DL
    Exists -->|no| DL[Download]
    DL --> Part{part file exists?}
    Part -->|yes| Range[GET with Range: bytes=N-]
    Part -->|no| Full[GET full]
    Range --> Status{status}
    Full --> Status
    Status -->|200| Truncate[truncate and write full body]
    Status -->|206| Append[seek to N and append]
    Status -->|other| Err
    Truncate --> Rename[rename .part -> dest]
    Append --> Rename
    Rename --> Verify2[VerifySHA256]
    Verify2 -->|ok| Return
    Verify2 -->|mismatch| Err
```

The coordinator URL is built from `BaseURL` + `/v1/models/{name}/download`, and
the worker secret is sent as `Authorization: Bearer <secret>`.

## 3. Files changed

| File | Responsibility | What changed |
|---|---|---|
| `internal/agent/runtime/modelstore.go` | New package | `ModelInfo`, `Store`, `NewStore`, `Store.Ensure`, `Download`, `VerifySHA256`, `validateFileName`. |
| `internal/agent/runtime/modelstore_test.go` | Tests | Fake `httptest` coordinator; full, resume, ignored-Range, checksum, Ensure, safety, and cancellation tests. |
| `docs/with-tasks-explained/task-019-agent-model-store.md` | This document | Created. |
| `docs/with-tasks-explained/README.md` | Index | Added task 019. |

No existing package was modified. `internal/agent/runtime` is deliberately a
subpackage so it can be tested without the worker's HTTP loop.

## 4. Functions and methods explained

### `type ModelInfo`

```go
type ModelInfo struct {
    Name, File, SHA256 string
    SizeBytes int64
}
```

The minimum an agent needs: what to ask for (`Name`), where to put it (`File`),
and how to verify it (`SHA256`). `SizeBytes` is metadata for callers; the
checksum is the authority.

### `type Store` and `NewStore`

```go
type Store struct {
    Dir, BaseURL, AuthToken string
    Client *http.Client
}
```

`Dir` is the local model directory, `BaseURL` is the coordinator root, and
`AuthToken` is the worker secret. `NewStore` fills in `http.DefaultClient` when
`Client` is nil. The fields are exported so tests and future callers can
configure it directly.

### `Store.Ensure`

```go
func (s *Store) Ensure(ctx context.Context, m ModelInfo) (string, error)
```

1. Validate `m.File` with `validateFileName`.
2. Ensure `Dir` exists.
3. If `Dir/File` exists and is a regular file, run `VerifySHA256`. On success,
   return the path **without any network call**. On mismatch, `VerifySHA256` has
   already deleted the file, so continue.
4. Build the download URL with `url.PathEscape(m.Name)`.
5. `Download` into the final path (which writes `.part` internally).
6. `VerifySHA256` the result. A failure deletes the file and returns an error.

Callers therefore never see a path to bytes that have not passed the checksum.

### `Download`

```go
func Download(ctx context.Context, client *http.Client, rawURL, authToken, dest string) error
```

1. Create the destination directory.
2. Stat `dest+".part"`. Its size becomes `offset`.
3. Build a context-aware GET; add `Authorization` and, when `offset > 0`,
   `Range: bytes=<offset>-`.
4. Branch on status:
   - `200 OK` → the server ignored `Range`; set `appendFrom = 0`.
   - `206 Partial Content` → append from `offset`.
   - `416 Range Not Satisfiable` → the partial file may already be complete;
     rename it to `dest` and let the checksum decide.
   - anything else → error.
5. Open the part file, truncate if restarting, seek to `appendFrom`, and
   `io.Copy` the body.
6. Rename `dest+".part"` to `dest` only after the copy succeeds.

Because the final name is never touched until the transfer finishes, a crash or
cancel leaves only a `.part` file, which the next call can resume.

### `VerifySHA256`

```go
func VerifySHA256(path, want string) error
```

Streams the file through `crypto/sha256` with `io.Copy`, so memory use is
constant regardless of model size. On mismatch it removes the file and returns
an error naming both digests. Removal is deliberate: it makes `Ensure`'s retry
correct without a second "should I delete this?" decision.

### `validateFileName`

Rejects empty names, absolute paths, `/`, `\`, `..`, `.`, and anything where
`filepath.Base(name) != name`. A model file must be a bare name inside `Dir`.
This mirrors the coordinator-side check so a compromised or buggy coordinator
cannot make the agent write outside its model directory.

## 5. Algorithms and logic

### Resumable transfer

The algorithm is "stat the part file, ask for the rest, append, rename".

- If no part exists: `offset = 0`, no `Range`, full body, truncate (no-op).
- If a part exists: `offset > 0`, `Range: bytes=offset-`.
  - `206` → the server honored it; seek to `offset` and append.
  - `200` → the server ignored it; truncate and write from 0. This is the
    correctness fallback required by servers/proxies that strip `Range`.

Time: O(bytes transferred). Space: O(1) memory (streamed).

### Streaming checksum

`sha256.New()` + `io.Copy` reads the file in fixed-size chunks. Space is
O(1) beyond the hash state (small constant). Time is O(file size).

### Ordering guarantee

`rename` is atomic on the same filesystem. A reader (Step 3.3's supervisor) only
ever sees a complete file at `dest`; a partial file is named `.part`.

## 6. Engineering decisions

| Decision | Why we chose it | Alternative | Trade-off |
|---|---|---|---|
| Write to `.part`, rename at the end | Readers never see a half file; resume is possible. | Write directly to `dest`. | One extra rename and a `.part` file to clean up on permanent failure. |
| Send `Range` when a part exists | Resume saves bandwidth on large models. | Always start over. | Must handle `200`, `206`, and `416`. |
| Treat `200` as "start over" | Some proxies ignore `Range`. | Trust the status blindly and append. | Re-downloads everything in that case. |
| Delete on checksum mismatch inside `VerifySHA256` | `Ensure` stays simple and always ends with either a valid file or an error. | Return an error and let callers delete. | A caller that only wanted to check a file also loses it. |
| `Ensure` verifies an existing file every time | A truncated or swapped file is caught. | Trust size or mtime. | Re-hashing a multi-GB file on every call; acceptable until a cache index is needed. |
| Configurable `Client` | Tests can use `httptest.Server.Client()`; production can add timeouts. | Use `http.DefaultClient` only. | Callers must remember to set timeouts. |
| No retry loop inside `Download` | Retries belong to the agent's backoff/state machine, not a byte pump. | Loop until success. | A caller must call again; `Ensure` makes that easy. |

## 7. Go concepts and patterns learned

- **`io.Copy` + `hash.Hash`:** `sha256.New()` is an `io.Writer`, so hashing is a
  stream, not a buffer.
- **`http.NewRequestWithContext`:** cancellation propagates to the transport and
  aborts a blocked body read.
- **`os.Rename`:** atomic within a filesystem; the basis of the
  write-then-publish pattern.
- **`net/url.PathEscape`:** escapes a model name for a URL path segment.
- **`errors.Is(err, os.ErrNotExist)`:** distinguishes "no part file" from a real
  filesystem error.
- **Status-code branching:** `200`, `206`, and `416` are different outcomes, not
  "success/failure".
- **Exported config struct:** simple dependency injection without a constructor
  matrix.

## 8. Testing explained

All tests use `httptest.Server` and a fake coordinator path
`/v1/models/{name}/download`; no real llama-server, model, or network is needed.

| Test | Proves |
|---|---|
| `TestDownloadFull` | Full body matches, checksum passes, `.part` is gone, no `Range` header on a fresh download, Bearer token sent. |
| `TestDownloadResumesFromHalf` | A pre-written half `.part` causes `Range: bytes=1500-`, appends the rest, final checksum matches. |
| `TestDownloadRestartsWhenServerIgnoresRange` | A server that returns `200` despite `Range` truncates the stale part and produces the full correct file. |
| `TestVerifySHA256RemovesCorruptFile` | One flipped byte fails verification and the file is deleted. |
| `TestEnsureSkipsValidFile` | A valid local file returns immediately with zero server hits. |
| `TestEnsureDownloadsMissingFile` | Missing file is downloaded once and verified. |
| `TestEnsureReplacesCorruptFile` | Corrupt local file is removed and re-downloaded. |
| `TestEnsureRejectsUnsafeFileName` | `../`, nested paths, backslashes, `..`, and empty names are rejected. |
| `TestDownloadStopsOnContextCancel` | Cancelling the context stops a blocked download. |

### Commands and real results

```text
$ go vet ./internal/agent/runtime
VET_EXIT=0
$ go test -race -count=3 ./internal/agent/runtime
ok  	node-agent/internal/agent/runtime	2.869s
TEST_EXIT=0
```

```text
$ go test -race -count=1 -v ./internal/agent/runtime
--- PASS: TestDownloadFull (0.03s)
--- PASS: TestDownloadResumesFromHalf (0.01s)
--- PASS: TestDownloadRestartsWhenServerIgnoresRange (0.00s)
--- PASS: TestVerifySHA256RemovesCorruptFile (0.00s)
--- PASS: TestEnsureSkipsValidFile (0.00s)
--- PASS: TestEnsureDownloadsMissingFile (0.01s)
--- PASS: TestEnsureReplacesCorruptFile (0.00s)
--- PASS: TestEnsureRejectsUnsafeFileName (0.00s)
--- PASS: TestDownloadStopsOnContextCancel (0.00s)
PASS
ok  	node-agent/internal/agent/runtime	3.312s
```

## 9. Execution walkthrough

1. `Ensure` is called with `{Name:"tiny", File:"tiny.gguf", SHA256:"ab12…"}`.
2. No local `tiny.gguf` exists, so it requests
   `http://coordinator/v1/models/tiny/download` with the worker secret.
3. `Download` sees no `.part`, sends a plain GET, and streams the body into
   `tiny.gguf.part`.
4. The copy finishes; `os.Rename` publishes `tiny.gguf`.
5. `VerifySHA256` streams the file. The digest matches, so `Ensure` returns the
   path.
6. On a later call the file exists and verifies, so no HTTP request is made.
7. If a previous run was interrupted, `tiny.gguf.part` exists; the next request
   sends `Range: bytes=<size>-` and appends the remainder before renaming.

## 10. Important lessons

- Publish files atomically: write to a temporary name, rename when complete.
- Resumption is two-sided: the client must send `Range`, and it must cope with
  a server that ignores it.
- Streaming checksums keep memory flat for gigabyte files.
- A single `Ensure` that ends in "valid path or error" is easier to wire into a
  supervisor than separate exists/download/verify calls.
- Validate file names again on the receiving side; do not trust metadata from
  another service.

## 11. Questions to test my understanding

1. Why is it safe for `Ensure` to delete a mismatching file inside
   `VerifySHA256`?
2. What would go wrong if `Download` renamed `.part` to `dest` before
   `io.Copy` finished?
3. How does the code decide between appending and truncating when the server
   replies `200` instead of `206`?
4. Why is `io.Copy` preferred over `os.ReadFile` for hashing?
5. Why does `Ensure` verify an existing file even though it was downloaded by
   the same code earlier?

## 12. Future considerations

- **Necessary now:** Step 3.3 consumes `Ensure` to get a verified path before
  starting `llama-server`.
- **Later:** an on-disk metadata index to avoid re-hashing unchanged files, a
  disk-space pre-check using `SizeBytes`/`min_ram_bytes`, and configurable
  timeouts/retries on the HTTP client.
- **Unnecessary at this stage:** parallel chunk downloads or a custom binary
  protocol; HTTP `Range` is sufficient for the fleet size.
