# Contributing a PC to the Team Compute Platform

Running the agent turns your computer into a worker. This page explains exactly
what that means before you install it.

## What the agent does

- Registers once with a join token and stores its worker identity in its data
  directory (`identity.json`).
- Sends a heartbeat every few seconds: CPU usage, RAM, loaded models, version.
- Keeps one WebSocket open to the coordinator to receive commands.
- Accepts only a small, fixed command set:
  - `load_model` / `unload_model`
  - `run_task` / `cancel_task`
  - `ping`, `drain`
- For `load_model`: downloads the model file from the coordinator, verifies its
  SHA-256 and size, and starts `llama-server` on `127.0.0.1` on a random port.
- For `run_task`: sends the prompt to the local `llama-server`, streams tokens
  back, and reports token counts.
- Serves `GET /specs` on its local listen address (`127.0.0.1:8080` by default)
  so an operator on the same machine can inspect it.

## What the agent does not do

- It does **not** accept arbitrary shell commands. There is no `exec` message
  type; the coordinator can only ask it to manage models and answer chats.
- It does not read files outside its data directory and models directory.
- It does not run as root. The service files run it as a normal user.
- It does not log prompts or answers. The coordinator also has tests asserting
  that prompt/answer content is not logged.
- It does not open a port to the network by default: `-listen` defaults to
  `127.0.0.1:8080`, and `llama-server` binds to `127.0.0.1` only.

## Requirements

- A `llama-server` binary (llama.cpp) on the machine.
- Enough RAM/disk for the models the operator asks you to load.
- Outbound access to the coordinator (mode 1: TCP 9090; mode 2: HTTPS 443, and
  the Caddy local CA must be trusted).

## Stop the agent

- **Foreground:** press Ctrl+C. It stops `llama-server` too.
- **systemd:** `sudo systemctl disable --now team-compute-agent`
- **launchd:** `launchctl bootout gui/$(id -u) ~/Library/LaunchAgents/com.teamcompute.agent.plist`
- **Windows:** `Stop-ScheduledTask -TaskName TeamComputeAgent`

## Remove the agent completely

1. Stop it with the command above.
2. Remove the service file:
   - systemd: `sudo rm /etc/systemd/system/team-compute-agent.service && sudo systemctl daemon-reload`
   - launchd: `rm ~/Library/LaunchAgents/com.teamcompute.agent.plist`
   - Windows: `Unregister-ScheduledTask -TaskName TeamComputeAgent -Confirm:$false`
3. Delete the binary and the data directory (this also deletes the identity and
   downloaded models):
   ```sh
   rm -rf "$HOME/.config/team-compute-agent"
   ```
4. Remove `TC_COORDINATOR` / `TC_TOKEN` from your environment or service file.

After removal the worker stays in the coordinator's history as offline. Its
worker ID will not come back unless the same `identity.json` is restored.

## Costs and expectations

- The agent only uses CPU/RAM while answering a task or loading a model.
- A task streams one answer at a time per worker.
- You can stop the agent at any time; an in-flight answer fails and the
  coordinator may retry it on another worker.
