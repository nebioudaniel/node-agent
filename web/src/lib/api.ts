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

/** Latest model lifecycle report from a worker's command channel. */
export type ModelState = {
  name: string;
  state: "loading" | "ready" | "failed" | "unloaded" | string;
  error?: string;
};

/** Model metadata registered with the coordinator. */
export type Model = {
  name: string;
  file: string;
  sha256: string;
  size_bytes: number;
  min_ram_bytes: number;
  context: number;
};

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
  model_state?: ModelState | null;
  status: WorkerStatus;
};

/** Response body from POST /v1/workers/{id}/models. */
export type LoadModelResponse = {
  name: string;
  state: string;
};

/** An API failure with the coordinator's status code and readable message. */
export class ApiError extends Error {
  readonly status: number;

  constructor(message: string, status: number) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

function redirectToLogin(): void {
  if (typeof window !== "undefined") {
    // A full navigation (rather than router.push) guarantees stale client
    // state is dropped when the session expires. This helper is not a React
    // component, so the router hook is not available here.
    // eslint-disable-next-line @next/next/no-location-assign-relative-destination
    window.location.href = "/login";
  }
}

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

/** Request body for POST /v1/chat/completions. */
export type ChatRequest = {
  model: string;
  messages: Array<{ role: string; content: string }>;
  max_tokens?: number;
};

/**
 * Start a streaming chat completion. The caller inspects the status (503 for
 * "no capacity") and reads the body with readSSE.
 */
export async function streamChat(
  req: ChatRequest,
  signal?: AbortSignal,
): Promise<Response> {
  const res = await fetch("/api/v1/chat/completions", {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req),
    signal,
  });

  if (res.status === 401) {
    redirectToLogin();
    throw new Error("unauthorized");
  }

  return res;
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

/** Fetch the registered models that can be loaded on a worker. */
export async function getModels(): Promise<Model[]> {
  const res = await fetch("/api/v1/models", {
    credentials: "same-origin",
    cache: "no-store",
  });

  if (res.status === 401) {
    redirectToLogin();
    throw new Error("unauthorized");
  }

  if (!res.ok) {
    throw new Error(`failed to load models: ${res.status}`);
  }

  return (await res.json()) as Model[];
}

/**
 * Ask a worker to load a model. The coordinator returns 202 when the command
 * was sent; the model is not ready yet. 409 means the request was refused
 * (offline worker, not enough RAM, no command channel) and 404 means the model
 * is unknown; in both cases the response body is a readable explanation.
 */
export async function loadModel(
  workerId: string,
  name: string,
): Promise<LoadModelResponse> {
  const res = await fetch(
    `/api/v1/workers/${encodeURIComponent(workerId)}/models`,
    {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ name }),
    },
  );

  if (res.status === 401) {
    redirectToLogin();
    throw new Error("unauthorized");
  }

  if (!res.ok) {
    const body = (await res.text()).trim();
    throw new ApiError(
      body || `failed to load model: ${res.status}`,
      res.status,
    );
  }

  return (await res.json()) as LoadModelResponse;
}
