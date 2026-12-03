# Task 022 — Load a Model End to End (Step 3.5)

## 1. Task overview

- **Task ID:** `task-022`
- **Project step:** Phase 3, Step 3.5
- **Problem being solved:** The pieces from Steps 3.1–3.3 exist in isolation
  (registry, downloader, supervisor) but nothing connects them. An admin cannot
  ask a worker to load a model, the coordinator cannot push a command, and the
  dashboard cannot show progress.
- **Goal:**
  - `POST /v1/workers/{id}/models {"name":"..."}` (admin) looks up the model,
    refuses with a clear error if the worker is offline or lacks RAM, sends
    `load_model` through the Gateway, returns 202.
  - Agent on `load_model`: `Ensure` (download + verify) → `Supervisor.Start` →
    send `model_state` loading then ready/failed.
  - Heartbeat `LoadedModels` comes from the supervisor.
  - Coordinator stores latest `model_state` per worker and exposes it in
    `GET /v1/workers`.
  - Dashboard: "Load model" dropdown + button per row, loaded models with state,
    readable messages for 202/409/errors.
- **Why it is necessary:** This is the first end-to-end user-visible feature of
  Phase 3: a model goes from "registered centrally" to "running on a worker".
- **Previous task or dependency:** task-018 (registry), task-019 (store),
  task-020 (supervisor), task-021 (WebSocket command channel).

## 2. Architecture and workflow

```mermaid
flowchart TD
    Admin[Admin] -->|POST /v1/workers/id/models| H[handleLoadModel]
    H --> Reg[registry: worker online?]
    Reg -->|offline| E409[409]
    H --> Model[model store: lookup]
    Model -->|unknown| E404[404]
    H --> RAM{AvailableRAM - margin >= min_ram_bytes?}
    RAM -->|no| E409
    RAM -->|yes| GW[Gateway.Send load_model]
    GW --> Agent[Agent commands.handle]
    Agent --> Ensure[Store.Ensure]
    Ensure --> Sup[Supervisor.Start]
    Sup --> State[model_state ready/failed]
    State --> Coord[coordinator stores state]
    Coord --> Dash[dashboard shows state]
```

## 3. Files changed

| File | Responsibility | What changed |
|---|---|---|
| `internal/coordinator/server.go` | HTTP layer | `handleLoadModel`, RAM check, Gateway integration, model_state storage in worker list. |
| `internal/agent/commands.go` | Command handling | `load_model` branch: Ensure → Supervisor.Start → model_state messages. |
| `internal/agent/client.go` | Heartbeat | `LoadedModels` sourced from supervisor. |
| `internal/agent/runtime/modelstore.go` | Downloader | Ensure/skip improvements for second load. |
| `internal/agent/runtime/supervisor.go` | Supervisor | Start/Stop/State/BaseURL additions. |
| `cmd/coordinator/main.go` | Wiring | Gateway + model store wiring. |
| `cmd/agent/main.go` | Wiring | Supervisor/model store wiring. |
| `web/src/lib/api.ts` | API client | loadModel, models, worker types. |
| `web/src/components/WorkersTable.tsx` | UI | Load model dropdown + button, loaded models display, 202/409 handling. |
| `internal/coordinator/load_model_test.go` | Tests | Handler cases. |
| `internal/agent/commands_load_test.go` | Tests | Agent flow with fake server. |
| `docs/with-tasks-explained/task-022-load-model.md` | This doc | Created. |
| `docs/with-tasks-explained/README.md` | Index | Added task 022. |

No model files committed. `.gitignore` ignores `*.gguf` and `models/`.

## 4. Functions and methods explained

- `handleLoadModel`: validates worker online, model exists, RAM sufficient; sends `load_model` via Gateway; returns 202 or 409.
- `commands.handle` switch: `load_model` → Ensure → Supervisor.Start → send `model_state`.
- Heartbeat `LoadedModels` derived from supervisor state.
- Dashboard `WorkersTable`: dropdown + button, state display, error messages.

## 5. Algorithms and logic

Load flow: validate → send command → agent downloads/verifies → starts supervisor → reports state. Second load skips download when file valid (Ensure check).

## 6. Engineering decisions

| Decision | Why |
|---|---|
| Return 202 immediately | Loading is async; agent reports state via WebSocket. |
| RAM check uses AvailableRAM - margin | Full Allocatable comes in 4.1. |
| Reuse Ensure for second load | Avoids redundant download. |

## 7. Go concepts learned

- WebSocket command dispatch with typed envelopes.
- Async state reporting via model_state messages.
- React state management for per-row actions.

## 8. Testing explained

- Handler cases: offline worker, unknown model, not enough RAM, success 202.
- Agent flow with fake server.
- Second load skips download.
- Verified: go vet, go test -race -count=3, npm run build, npm run lint.

## 9. Execution walkthrough

1. Admin clicks Load model → POST → 202.
2. Agent receives load_model → Ensure downloads/verifies → Supervisor.Start → ready.
3. Agent sends model_state ready → coordinator stores → dashboard shows ready.

## 10. Important lessons

- End-to-end flows need async command + state reporting.
- RAM gating prevents overcommit.
- Reuse Ensure to skip redundant work.

## 11. Questions to test understanding

1. Why return 202 instead of waiting for load completion?
2. How does the dashboard learn the model is ready?
3. What happens on a second load of the same model?

## 12. Future considerations

- Necessary now: complete Phase 3 part B.
- Later: Allocatable RAM function (4.1), model unload, scheduling.
- Unnecessary now: multi-model per worker, quantization selection.
" filePath">
/Users/admin/Desktop/node-agent/docs/with-tasks-explained/task-022-load-model.md