import { describe, expect, it } from "vitest";
import { readSSE, type SSEEvent } from "./stream";

function responseFrom(chunks: Array<string | Uint8Array>): Response {
  const encoder = new TextEncoder();
  return new Response(
    new ReadableStream<Uint8Array>({
      start(controller) {
        for (const chunk of chunks) {
          controller.enqueue(
            typeof chunk === "string" ? encoder.encode(chunk) : chunk,
          );
        }
        controller.close();
      },
    }),
  );
}

async function collect(res: Response): Promise<SSEEvent[]> {
  const events: SSEEvent[] = [];
  for await (const event of readSSE(res)) {
    events.push(event);
  }
  return events;
}

describe("readSSE", () => {
  it("handles events split across chunks", async () => {
    const events = await collect(
      responseFrom([
        'data: {"wor',
        'ker":"a"}\n\ndata: {"wor',
        'ker":"b"}\n\n',
      ]),
    );
    expect(events).toEqual([
      { event: undefined, data: '{"worker":"a"}' },
      { event: undefined, data: '{"worker":"b"}' },
    ]);
  });

  it("handles a data line split in the middle", async () => {
    const events = await collect(responseFrom(["data: hel", "lo\n\n"]));
    expect(events).toEqual([{ event: undefined, data: "hello" }]);
  });

  it("handles multi-byte UTF-8 split across chunks", async () => {
    const bytes = new TextEncoder().encode("data: 🎉 done\n\n");
    const emojiStart = bytes.indexOf(0xf0);
    const cut = emojiStart + 2; // split inside the 4-byte emoji
    const events = await collect(
      responseFrom([bytes.slice(0, cut), bytes.slice(cut)]),
    );
    expect(events).toEqual([{ event: undefined, data: "🎉 done" }]);
  });

  it("emits the final event when the last chunk has no blank line", async () => {
    const events = await collect(responseFrom(["data: tail"]));
    expect(events).toEqual([{ event: undefined, data: "tail" }]);
  });

  it("reads an event: error frame with its data", async () => {
    const events = await collect(
      responseFrom(['event: error\ndata: {"error":"worker_lost"}\n\n']),
    );
    expect(events).toEqual([
      { event: "error", data: '{"error":"worker_lost"}' },
    ]);
  });

  it("reads the [DONE] sentinel", async () => {
    const events = await collect(responseFrom(["data: [DONE]\n\n"]));
    expect(events).toEqual([{ event: undefined, data: "[DONE]" }]);
  });
});
