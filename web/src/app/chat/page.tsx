"use client";

import Link from "next/link";
import { useEffect, useRef, useState } from "react";
import {
  getModels,
  streamChat,
  type ChatRequest,
  type Model,
} from "@/lib/api";
import { readSSE } from "@/lib/stream";

type Turn = {
  id: number;
  prompt: string;
  answer: string;
  worker: string | null;
  error: string | null;
  pending: boolean;
};

function readableError(raw: string): string {
  try {
    const body = JSON.parse(raw) as { error?: string };
    if (body.error === "worker_lost") {
      return "The worker was lost while answering. No retry was attempted because part of the answer was already shown.";
    }
    if (body.error) {
      return body.error;
    }
  } catch {
    // A plain text error is still useful.
  }
  return raw;
}

export default function ChatPage() {
  const [models, setModels] = useState<Model[]>([]);
  const [selectedModel, setSelectedModel] = useState("");
  const [input, setInput] = useState("");
  const [turns, setTurns] = useState<Turn[]>([]);
  const [busy, setBusy] = useState(false);
  const [listError, setListError] = useState<string | null>(null);
  const controllerRef = useRef<AbortController | null>(null);
  const nextId = useRef(0);

  useEffect(() => {
    let cancelled = false;
    getModels()
      .then((list) => {
        if (cancelled) return;
        setModels(list);
        if (list.length > 0) {
          setSelectedModel(list[0].name);
        }
      })
      .catch((err: unknown) => {
        if (!cancelled) {
          setListError(err instanceof Error ? err.message : "unknown error");
        }
      });
    return () => {
      cancelled = true;
    };
  }, []);

  useEffect(() => {
    return () => {
      controllerRef.current?.abort();
    };
  }, []);

  function patchTurn(id: number, patch: Partial<Turn>) {
    setTurns((prev) => prev.map((t) => (t.id === id ? { ...t, ...patch } : t)));
  }

  function appendAnswer(id: number, text: string) {
    setTurns((prev) =>
      prev.map((t) => (t.id === id ? { ...t, answer: t.answer + text } : t)),
    );
  }

  async function send(promptOverride?: string) {
    const prompt = (promptOverride ?? input).trim();
    if (!prompt || !selectedModel || busy) return;

    const id = nextId.current++;
    const messages: ChatRequest["messages"] = [
      { role: "user", content: prompt },
    ];
    setTurns((prev) => [
      ...prev,
      { id, prompt, answer: "", worker: null, error: null, pending: true },
    ]);
    setInput("");
    setBusy(true);

    const controller = new AbortController();
    controllerRef.current = controller;

    try {
      const res = await streamChat(
        { model: selectedModel, messages, max_tokens: 512 },
        controller.signal,
      );

      if (!res.ok) {
        let message = `Request failed with status ${res.status}.`;
        try {
          const body = (await res.json()) as { error?: string };
          if (body.error === "no capacity") {
            message =
              "No capacity right now: no online worker has room for this model. Try again in a moment.";
          } else if (body.error) {
            message = body.error;
          }
        } catch {
          const text = (await res.text()).trim();
          if (text) message = text;
        }
        patchTurn(id, { error: message, pending: false });
        return;
      }

      for await (const event of readSSE(res)) {
        if (event.data === "[DONE]") {
          break;
        }
        if (event.event === "error") {
          patchTurn(id, {
            error: readableError(event.data),
            pending: false,
          });
          return;
        }

        try {
          const parsed = JSON.parse(event.data) as {
            worker?: string;
            choices?: Array<{ delta?: { content?: string } }>;
          };
          if (typeof parsed.worker === "string") {
            patchTurn(id, { worker: parsed.worker });
            continue;
          }
          const delta = parsed.choices?.[0]?.delta?.content;
          if (delta) {
            appendAnswer(id, delta);
          }
        } catch {
          // Ignore a malformed frame; the stream will send [DONE] or an error.
        }
      }
      patchTurn(id, { pending: false });
    } catch (err) {
      const message = controller.signal.aborted
        ? "Stopped by you."
        : err instanceof Error
          ? err.message
          : "unknown error";
      patchTurn(id, {
        error: message,
        pending: false,
      });
    } finally {
      controllerRef.current = null;
      setBusy(false);
    }
  }

  return (
    <main className="mx-auto flex w-full max-w-4xl flex-1 flex-col gap-6 px-6 py-10">
      <header className="flex flex-wrap items-baseline justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold tracking-tight">Chat</h1>
          <p className="mt-1 text-sm text-zinc-500">
            Ask a worker that has the model loaded. Tokens appear as they arrive.
          </p>
        </div>
        <Link href="/" className="text-sm text-zinc-600 underline dark:text-zinc-400">
          Back to workers
        </Link>
      </header>

      {listError ? (
        <p className="rounded border border-amber-300 bg-amber-50 px-3 py-2 text-sm text-amber-800 dark:border-amber-800 dark:bg-amber-950 dark:text-amber-300">
          Could not load the model list: {listError}
        </p>
      ) : null}

      <form
        onSubmit={(event) => {
          event.preventDefault();
          void send();
        }}
        className="flex flex-col gap-3 rounded-lg border border-zinc-200 p-4 dark:border-zinc-800"
      >
        <label className="flex flex-col gap-1 text-sm text-zinc-600 dark:text-zinc-400">
          Model
          <select
            value={selectedModel}
            onChange={(event) => setSelectedModel(event.target.value)}
            disabled={busy || models.length === 0}
            className="rounded border border-zinc-300 bg-white px-2 py-1 text-zinc-900 outline-none disabled:opacity-60 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-100"
          >
            {models.length === 0 ? (
              <option value="">No models registered</option>
            ) : (
              models.map((model) => (
                <option key={model.name} value={model.name}>
                  {model.name}
                </option>
              ))
            )}
          </select>
        </label>

        <label className="flex flex-col gap-1 text-sm text-zinc-600 dark:text-zinc-400">
          Message
          <textarea
            value={input}
            onChange={(event) => setInput(event.target.value)}
            rows={3}
            placeholder="Ask the model something…"
            className="rounded border border-zinc-300 bg-white px-3 py-2 text-zinc-900 outline-none focus:border-zinc-500 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-100"
          />
        </label>

        <div className="flex items-center gap-3">
          <button
            type="submit"
            disabled={busy || !selectedModel || input.trim() === ""}
            className="rounded bg-zinc-900 px-4 py-2 text-sm font-medium text-white hover:bg-zinc-700 disabled:opacity-60 dark:bg-zinc-100 dark:text-zinc-900 dark:hover:bg-zinc-300"
          >
            {busy ? "Waiting…" : "Send"}
          </button>
          <button
            type="button"
            onClick={() => controllerRef.current?.abort()}
            disabled={!busy}
            className="rounded border border-zinc-300 px-4 py-2 text-sm font-medium text-zinc-700 disabled:opacity-60 dark:border-zinc-700 dark:text-zinc-300"
          >
            Stop
          </button>
        </div>
      </form>

      <section className="flex flex-col gap-4">
        {turns.length === 0 ? (
          <p className="text-sm text-zinc-500">No answers yet.</p>
        ) : null}
        {turns.map((turn) => (
          <article
            key={turn.id}
            className="rounded-lg border border-zinc-200 p-4 dark:border-zinc-800"
          >
            <p className="text-sm font-medium">You: {turn.prompt}</p>
            {turn.answer ? (
              <p className="mt-3 whitespace-pre-wrap text-sm text-zinc-800 dark:text-zinc-200">
                {turn.answer}
              </p>
            ) : null}
            {turn.worker ? (
              <p className="mt-2 text-xs text-zinc-500">
                answered by {turn.worker}
              </p>
            ) : null}
            {turn.pending ? (
              <p className="mt-2 text-xs text-zinc-500">Streaming…</p>
            ) : null}
            {turn.error ? (
              <div className="mt-3 flex flex-wrap items-center gap-3 rounded border border-red-300 bg-red-50 px-3 py-2 text-sm text-red-800 dark:border-red-800 dark:bg-red-950 dark:text-red-300">
                <span>{turn.error}</span>
                <button
                  type="button"
                  onClick={() => void send(turn.prompt)}
                  className="rounded border border-red-400 px-2 py-1 text-xs font-medium"
                >
                  Retry
                </button>
              </div>
            ) : null}
          </article>
        ))}
      </section>
    </main>
  );
}
