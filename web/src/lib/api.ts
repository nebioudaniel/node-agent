// Types mirror the coordinator's JSON, which uses snake_case field names.
// Keep this file in sync with internal/coordinator/registry.View and
// internal/api.Heartbeat.

export type Heartbeat = {
  worker_id: string;
  seq: number;
  sent_at: string;
  agent_version: string;
  cpu_percent: number;
  ram_total_bytes: number;
  ram_available_bytes: number;
  active_tasks: number;
  loaded_models: string[];
};

export type WorkerStatus = "online" | "stale" | "offline" | "pending";

export type Worker = {
  id: string;
  hostname: string;
  os: string;
  arch: string;
  cpu_model: string;
  cpu_cores: number;
  ram_total_bytes: number;
  labels: Record<string, string> | null;
  last_seen: string;
  last: Heartbeat;
  status: WorkerStatus;
};

/** Sent to POST /v1/admin/login. */
export type LoginRequest = {
  password: string;
};

/**
 * Fetch the worker list through the Next.js /api rewrite.
 *
 * The coordinator returns 401 when the admin session cookie is missing or
 * expired. In that case we send the browser to /login and reject so callers do
 * not try to render an empty list as if it were real data.
 */
export async function getWorkers(): Promise<Worker[]> {
  const res = await fetch("/api/v1/workers", {
    credentials: "same-origin",
    cache: "no-store",
  });

  if (res.status === 401) {
    if (typeof window !== "undefined") {
      // A full navigation (rather than router.push) guarantees stale client
      // state is dropped when the session expires. This helper is not a React
      // component, so the router hook is not available here.
      // eslint-disable-next-line @next/next/no-location-assign-relative-destination
      window.location.href = "/login";
    }
    throw new Error("unauthorized");
  }

  if (!res.ok) {
    throw new Error(`failed to load workers: ${res.status}`);
  }

  return (await res.json()) as Worker[];
}

/** Log in with the admin password. The coordinator sets the session cookie. */
export async function login(password: string): Promise<boolean> {
  const res = await fetch("/api/v1/admin/login", {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ password } satisfies LoginRequest),
  });

  return res.ok;
}
