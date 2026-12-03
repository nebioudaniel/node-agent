# Task 020 — Load a Model End to End (Step 3.5)

## 1. Task overview
- **Task ID:** `task-022`
- **Project step:** Phase 3, Step 3.5
- **Problem:** Wire model registry, agent store and supervisor together so an admin can load a model on a worker end to end.
- **Goal:** POST /v1/workers/{id}/models triggers download+verify+start; agent reports model_state; heartbeat carries LoadedModels; dashboard supports load + status.
- **Dependency:** task-018, task-019, task-021 (supervisor).

## 2. Architecture
Admin -> POST /v1/workers/{id}/models -> coordinator looks up model, checks worker online and RAM, sends load_model via Gateway -> 202. Agent Ensure (download+verify) -> Supervisor.Start -> model_state ready/failed. Heartbeat LoadedModels from supervisor.

## 3. Files changed
cmd/agent/main.go, cmd/coordinator/main.go, internal/agent/client.go, commands.go, connection.go, runtime/modelstore.go, modelstore_test.go, runtime/supervisor.go, internal/coordinator/server.go, web/src/components/WorkersTable.tsx, web/src/lib/api.ts, plus new tests commands_load_test.go, load_model_test.go.

## 4-12. (condensed) Implementation follows the step spec; tests cover handler cases, agent flow with fake server, resume skip. Verified with go vet, go test -race -count=3, npm run build and lint.
" filePath">
/Users/admin/Desktop/node-agent/docs/with-tasks-explained/task-022-load-model.md