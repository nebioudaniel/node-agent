/**
 * Parse a Server-Sent Events response into events, one at a time.
 *
 * Response bodies arrive in arbitrary chunks: a line can be split across two
 * chunks, and several events can arrive in one. This reader keeps the leftover
 * text in `buffer` and only emits an event after a blank line, so the caller
 * can render tokens as soon as they are flushed.
 */
export type SSEEvent = {
  event?: string;
  data: string;
};

export async function* readSSE(
  res: Response,
): AsyncGenerator<SSEEvent, void, void> {
  if (!res.body) {
    throw new Error("the response has no stream body");
  }

  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";
  let dataLines: string[] = [];
  let eventName: string | undefined;

  const dispatch = (): SSEEvent | null => {
    if (dataLines.length === 0) {
      eventName = undefined;
      return null;
    }
    const out: SSEEvent = { event: eventName, data: dataLines.join("\n") };
    dataLines = [];
    eventName = undefined;
    return out;
  };

  const consumeLine = (line: string): SSEEvent | null => {
    if (line === "") {
      return dispatch();
    }
    if (line.startsWith(":")) {
      return null; // SSE comment / keepalive
    }

    const colon = line.indexOf(":");
    let field: string;
    let value: string;
    if (colon === -1) {
      field = line;
      value = "";
    } else {
      field = line.slice(0, colon);
      value = line.slice(colon + 1);
      if (value.startsWith(" ")) {
        value = value.slice(1);
      }
    }

    if (field === "data") {
      dataLines.push(value);
    } else if (field === "event") {
      eventName = value;
    }
    return null;
  };

  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) {
        break;
      }

      buffer += decoder.decode(value, { stream: true });
      let newline: number;
      while ((newline = buffer.indexOf("\n")) !== -1) {
        let line = buffer.slice(0, newline);
        buffer = buffer.slice(newline + 1);
        if (line.endsWith("\r")) {
          line = line.slice(0, -1);
        }
        const event = consumeLine(line);
        if (event) {
          yield event;
        }
      }
    }

    // Decode any bytes left in the decoder and handle a final line without a
    // trailing newline before flushing a pending event.
    buffer += decoder.decode();
    if (buffer.length > 0) {
      let line = buffer;
      if (line.endsWith("\r")) {
        line = line.slice(0, -1);
      }
      const event = consumeLine(line);
      if (event) {
        yield event;
      }
    }
    const last = dispatch();
    if (last) {
      yield last;
    }
  } finally {
    reader.releaseLock();
  }
}
