# Task Documentation Index

This directory contains educational explanations for each implementation task in the Team Compute Platform (`node-agent`). Each task has its own Markdown document covering WHAT was built, WHY, HOW it works, the engineering decisions, Go concepts, tests, and lessons.

## Completed tasks

| Task ID | Name | Project step | Document |
|---|---|---|---|
| `task-001` | In-Memory Worker Registry | Step 1.2 | [task-001-in-memory-registry.md](./task-001-in-memory-registry.md) |
| `task-002` | Register Endpoint | Step 1.3 | [task-002-register-endpoint.md](./task-002-register-endpoint.md) |
| `task-003` | Authenticated Heartbeat + Worker List | Step 1.4 | [task-003-authenticated-heartbeat.md](./task-003-authenticated-heartbeat.md) |
| `task-004` | Sweeper (log status transitions) | Step 1.5 | [task-004-sweeper.md](./task-004-sweeper.md) |
| `task-005` | Backoff with Jitter | Step 1.7 | [task-005-backoff.md](./task-005-backoff.md) |
| `task-006` | Identity (load/save/delete) | Step 1.6 | [task-006-identity.md](./task-006-identity.md) |
| `task-007` | Agent client and heartbeat loop | Step 1.8 | [task-007-agent-client.md](./task-007-agent-client.md) |
| `task-008` | Wire agent to coordinator | Step 1.9 | [task-008-agent-wiring.md](./task-008-agent-wiring.md) |
| `task-009` | Join tokens and registration enforcement | Step 1.10 | [task-009-join-tokens.md](./task-009-join-tokens.md) |
| `task-010` | Three-agent HTTP integration test | Step 1.11 | [task-010-agent-integration-test.md](./task-010-agent-integration-test.md) |
| `task-011` | PostgreSQL persistence | Step 1.12 | [task-011-postgres-persistence.md](./task-011-postgres-persistence.md) |
| `task-012` | Metrics Sampler | Step 2.1 | [task-012-metrics-sampler.md](./task-012-metrics-sampler.md) |
| `task-013` | Live Heartbeat Numbers | Step 2.2 | [task-013-live-heartbeat.md](./task-013-live-heartbeat.md) |
| `task-014` | Admin Login with Password and Sessions | Step 2.3 | [task-014-admin-login.md](./task-014-admin-login.md) |
| `task-015` | Next.js Worker Dashboard | Step 2.4 | [task-015-dashboard.md](./task-015-dashboard.md) |
| `task-016` | Label Filter on the Dashboard | Step 2.5 | [task-016-label-filter.md](./task-016-label-filter.md) |
| `task-017` | Phase 3 housekeeping: docs + drop `workers.status` | Step 0 | [task-017-housekeeping.md](./task-017-housekeeping.md) |
| `task-018` | Model registry and download | Step 3.1 | [task-018-model-registry.md](./task-018-model-registry.md) |
| `task-019` | Agent model store (resume + checksum) | Step 3.2 | [task-019-agent-model-store.md](./task-019-agent-model-store.md) |
| `task-020` | Runtime supervisor (llama-server) | Step 3.3 | [task-020-supervisor.md](./task-020-supervisor.md) |
| `task-021` | WebSocket command channel | Step 3.4 | [task-021-websocket-commands.md](./task-021-websocket-commands.md) |
| `task-022` | Load a model end to end | Step 3.5 | [task-022-load-model.md](./task-022-load-model.md) |
| `task-023` | Allocatable RAM and scheduler pick | Step 4.1 | [task-023-scheduler.md](./task-023-scheduler.md) |
| `task-024` | Tasks and the reaper | Step 4.2 | [task-024-tasks.md](./task-024-tasks.md) |
| `task-025` | run_task messages (partial) | Step 4.3 | [task-025-run-task.md](./task-025-run-task.md) |
| `task-026` | Chat endpoint with SSE | Step 4.4 | [task-026-chat-sse.md](./task-026-chat-sse.md) |
| `task-027` | Failure handling | Step 4.5 | [task-027-failure-handling.md](./task-027-failure-handling.md) |
| `task-028` | Chat page | Step 4.6 | [task-028-chat-page.md](./task-028-chat-page.md) |
| `task-029` | Leak audit and SSE parser tests | Phase 4 follow-up | [task-029-no-leaks-sse-tests.md](./task-029-no-leaks-sse-tests.md) |
| `task-030` | Full acceptance test, Phases 0–4 | Acceptance | [task-030-acceptance-test.md](./task-030-acceptance-test.md) |
| `task-031` | Full acceptance test, Phases 0–4 (re-run; honest PASS/FAIL/NOT RUN) | Acceptance | [task-031-acceptance-test.md](./task-031-acceptance-test.md) |
| `task-032` | Phase 5A: deploy and install (images, Compose+Caddy, agent cross-builds, service files, docs, smoke.sh) | Phase 5A | [task-032-agent-install.md](./task-032-agent-install.md) |
| `task-033` | Phase 5B.1: users, roles, and sessions (UserStore/SessionStore, requireUser/requireAdmin, rate-limited login, Postgres sessions) | Phase 5B | [task-033-users-roles-sessions.md](./task-033-users-roles-sessions.md) |
| `task-034` | Phase 5B.2: quotas (per-user daily token limit, max concurrent tasks, global max_tokens cap, admin quota endpoints) | Phase 5B | [task-034-quotas.md](./task-034-quotas.md) |
| `task-035` | Two-PC test plan | Phase 4 verification | [task-035-two-pc-test.md](./task-035-two-pc-test.md) |
| `task-036` | Full acceptance test + friend pack | Phases 0–4 verification | [task-036-full-acceptance-test.md](./task-036-full-acceptance-test.md) |

## Conventions

- Tasks are numbered sequentially (`task-001`, `task-002`, …). Never overwrite a previous task explanation.
- If an existing task is modified later, add a new document explaining the change and link it to the previous task.
- Each document follows the 12-section format from the `with-tasks-explained` OpenCode skill: task overview, architecture/workflow, files changed, functions/methods explained, algorithms/logic, engineering decisions, Go concepts/patterns, testing, execution walkthrough, important lessons, quiz questions, future considerations.

## How to use

Read a task document when you want to understand the implementation behind a feature without re-asking. The documents are specific to the actual code in this repository — they describe real functions, real test results, and real trade-offs, not invented examples.