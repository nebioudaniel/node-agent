"use client";

import { useEffect, useState } from "react";
import { getWorkers, type Worker } from "@/lib/api";

const REFRESH_MS = 3000;

function relativeTime(iso: string): string {
  if (!iso || iso.startsWith("0001-01-01")) {
    return "never";
  }

  const then = new Date(iso).getTime();
  if (Number.isNaN(then)) {
    return "unknown";
  }

  const seconds = Math.max(0, Math.round((Date.now() - then) / 1000));
  if (seconds < 5) return "just now";
  if (seconds < 60) return `${seconds}s ago`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m ago`;
  if (seconds < 86400) return `${Math.floor(seconds / 3600)}h ago`;
  return `${Math.floor(seconds / 86400)}d ago`;
}

function statusClasses(status: Worker["status"]): string {
  switch (status) {
    case "online":
      return "bg-green-100 text-green-800 dark:bg-green-900/40 dark:text-green-300";
    case "stale":
      return "bg-amber-100 text-amber-800 dark:bg-amber-900/40 dark:text-amber-300";
    case "offline":
      return "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-300";
    default:
      return "bg-zinc-100 text-zinc-700 dark:bg-zinc-800 dark:text-zinc-300";
  }
}

function labelsText(labels: Record<string, string> | null): string {
  if (!labels || Object.keys(labels).length === 0) {
    return "—";
  }
  return Object.entries(labels)
    .map(([key, value]) => `${key}=${value}`)
    .join(", ");
}

function freeRAMGB(bytes: number): string {
  return (bytes / 1_000_000_000).toFixed(1);
}

export default function WorkersTable() {
  const [workers, setWorkers] = useState<Worker[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [loaded, setLoaded] = useState(false);
  const [labelFilter, setLabelFilter] = useState("");

  useEffect(() => {
    let cancelled = false;

    async function refresh() {
      try {
        const next = await getWorkers();
        if (!cancelled) {
          setWorkers(next);
          setError(null);
        }
      } catch (err) {
        if (!cancelled) {
          setError(err instanceof Error ? err.message : "unknown error");
        }
      } finally {
        if (!cancelled) {
          setLoaded(true);
        }
      }
    }

    void refresh();
    const timer = setInterval(() => {
      void refresh();
    }, REFRESH_MS);

    return () => {
      cancelled = true;
      clearInterval(timer);
    };
  }, []);

  // Every distinct label value across all workers, for the filter dropdown.
  const labelOptions = Array.from(
    new Set(workers.flatMap((worker) => Object.values(worker.labels ?? {}))),
  ).sort();

  const visibleWorkers =
    labelFilter === ""
      ? workers
      : workers.filter((worker) =>
          Object.values(worker.labels ?? {}).includes(labelFilter),
        );

  return (
    <section className="w-full">
      <div className="mb-4 flex flex-wrap items-baseline justify-between gap-3">
        <h2 className="text-lg font-semibold">Workers</h2>
        <div className="flex flex-wrap items-center gap-4">
          <label className="flex items-center gap-2 text-sm text-zinc-600 dark:text-zinc-400">
            Label
            <select
              value={labelFilter}
              onChange={(event) => setLabelFilter(event.target.value)}
              className="rounded border border-zinc-300 bg-white px-2 py-1 text-sm text-zinc-900 outline-none focus:border-zinc-500 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-100"
            >
              <option value="">All labels</option>
              {labelOptions.map((value) => (
                <option key={value} value={value}>
                  {value}
                </option>
              ))}
            </select>
          </label>
          <p className="text-sm text-zinc-500">
            {visibleWorkers.length} of {workers.length}{" "}
            {workers.length === 1 ? "worker" : "workers"} · refreshes every{" "}
            {REFRESH_MS / 1000}s
          </p>
        </div>
      </div>

      {error ? (
        <p className="mb-4 rounded border border-red-300 bg-red-50 px-3 py-2 text-sm text-red-800 dark:border-red-800 dark:bg-red-950 dark:text-red-300">
          {error}
        </p>
      ) : null}

      <div className="overflow-x-auto rounded-lg border border-zinc-200 dark:border-zinc-800">
        <table className="min-w-full divide-y divide-zinc-200 text-left text-sm dark:divide-zinc-800">
          <thead className="bg-zinc-50 text-xs uppercase tracking-wide text-zinc-500 dark:bg-zinc-900 dark:text-zinc-400">
            <tr>
              <th className="px-4 py-3 font-medium">Name</th>
              <th className="px-4 py-3 font-medium">Label</th>
              <th className="px-4 py-3 font-medium">Status</th>
              <th className="px-4 py-3 font-medium">Last seen</th>
              <th className="px-4 py-3 text-right font-medium">CPU %</th>
              <th className="px-4 py-3 text-right font-medium">Free RAM (GB)</th>
              <th className="px-4 py-3 font-medium">Loaded models</th>
              <th className="px-4 py-3 text-right font-medium">Active tasks</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-zinc-200 dark:divide-zinc-800">
            {visibleWorkers.map((worker) => (
              <tr key={worker.id} className="bg-white dark:bg-zinc-950">
                <td className="px-4 py-3 font-medium">{worker.hostname}</td>
                <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                  {labelsText(worker.labels)}
                </td>
                <td className="px-4 py-3">
                  <span
                    className={`inline-flex rounded-full px-2 py-0.5 text-xs font-semibold ${statusClasses(worker.status)}`}
                  >
                    {worker.status}
                  </span>
                </td>
                <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                  {relativeTime(worker.last_seen)}
                </td>
                <td className="px-4 py-3 text-right tabular-nums">
                  {worker.last.cpu_percent.toFixed(1)}
                </td>
                <td className="px-4 py-3 text-right tabular-nums">
                  {freeRAMGB(worker.last.ram_available_bytes)}
                </td>
                <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                  {worker.last.loaded_models.length > 0
                    ? worker.last.loaded_models.join(", ")
                    : "—"}
                </td>
                <td className="px-4 py-3 text-right tabular-nums">
                  {worker.last.active_tasks}
                </td>
              </tr>
            ))}
            {loaded && workers.length === 0 ? (
              <tr>
                <td
                  colSpan={8}
                  className="px-4 py-8 text-center text-zinc-500"
                >
                  No workers have registered yet.
                </td>
              </tr>
            ) : null}
            {loaded && workers.length > 0 && visibleWorkers.length === 0 ? (
              <tr>
                <td
                  colSpan={8}
                  className="px-4 py-8 text-center text-zinc-500"
                >
                  No workers match the label “{labelFilter}”.
                </td>
              </tr>
            ) : null}
            {!loaded ? (
              <tr>
                <td
                  colSpan={8}
                  className="px-4 py-8 text-center text-zinc-500"
                >
                  Loading…
                </td>
              </tr>
            ) : null}
          </tbody>
        </table>
      </div>
    </section>
  );
}
