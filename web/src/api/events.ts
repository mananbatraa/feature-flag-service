/** A change notice from GET /api/v1/events. */
export interface ChangeNotice {
  env: string;
  kind: "flag" | "segment" | "apikey" | "schedule" | "resync";
  key: string;
  deleted?: boolean;
  envVersion: number;
}

export type LiveStatus = "connecting" | "live" | "offline";

export interface WatchOptions {
  token: string;
  /** Called after every (re)connect: changes made while disconnected are not replayed. */
  onReady: () => void;
  onChange: (c: ChangeNotice) => void;
  onStatus: (s: LiveStatus) => void;
  signal: AbortSignal;
  fetch?: typeof fetch;
  /** Reconnect delay bounds in ms (jittered exponential backoff). */
  minDelay?: number;
  maxDelay?: number;
}

/** Parses a text/event-stream body, calling onEvent per dispatched event. */
export async function readSSE(body: ReadableStream<Uint8Array>, onEvent: (name: string, data: string) => void): Promise<void> {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let buf = "";
  let name = "";
  let data: string[] = [];
  for (;;) {
    const { value, done } = await reader.read();
    if (done) return;
    buf += decoder.decode(value, { stream: true });
    let nl: number;
    while ((nl = buf.search(/\r?\n/)) >= 0) {
      const line = buf.slice(0, nl);
      buf = buf.slice(nl + (buf[nl] === "\r" ? 2 : 1));
      if (line === "") {
        if (data.length > 0 || name) onEvent(name || "message", data.join("\n"));
        name = "";
        data = [];
      } else if (line.startsWith(":")) {
        // comment / heartbeat
      } else {
        const i = line.indexOf(":");
        const field = i < 0 ? line : line.slice(0, i);
        const val = i < 0 ? "" : line.slice(i + 1).replace(/^ /, "");
        if (field === "event") name = val;
        else if (field === "data") data.push(val);
      }
    }
  }
}

class Fatal extends Error {}

const sleep = (ms: number, signal: AbortSignal) =>
  new Promise<void>((resolve) => {
    const t = setTimeout(resolve, ms);
    signal.addEventListener("abort", () => (clearTimeout(t), resolve()), { once: true });
  });

/**
 * Watches the admin change feed until signal aborts, reconnecting with
 * backoff. EventSource cannot send an Authorization header, so this reads
 * the stream with fetch. A 401/403/404 stops watching (bad token, or a
 * server without the endpoint): the dashboard then falls back to polling.
 */
export async function watchChanges(o: WatchOptions): Promise<void> {
  const doFetch = o.fetch ?? fetch;
  const min = o.minDelay ?? 1000;
  const maxDelay = o.maxDelay ?? 30_000;
  let attempt = 0;
  while (!o.signal.aborted) {
    o.onStatus("connecting");
    try {
      const res = await doFetch("/api/v1/events", { headers: { Authorization: `Bearer ${o.token}`, Accept: "text/event-stream" }, signal: o.signal });
      if ([401, 403, 404].includes(res.status)) throw new Fatal(`events: HTTP ${res.status}`);
      if (!res.ok || !res.body) throw new Error(`events: HTTP ${res.status}`);
      await readSSE(res.body, (name, data) => {
        if (name === "ready") {
          attempt = 0;
          o.onStatus("live");
          o.onReady();
        } else if (name === "change") {
          try {
            o.onChange(JSON.parse(data) as ChangeNotice);
          } catch {
            /* ignore malformed event */
          }
        }
      });
    } catch (err) {
      if (o.signal.aborted) break;
      if (err instanceof Fatal) {
        o.onStatus("offline");
        return;
      }
    }
    if (o.signal.aborted) break;
    o.onStatus("offline");
    const delay = Math.min(maxDelay, min * 2 ** attempt++);
    await sleep(delay / 2 + Math.random() * (delay / 2), o.signal);
  }
}

/** The query keys a change makes stale. */
export function staleKeys(c: ChangeNotice): unknown[][] {
  switch (c.kind) {
    case "flag":
      return [["flags"], ["flag", c.key], ["audit"]];
    case "segment":
      return [["segments", c.env], ["audit"]];
    case "apikey":
      return [["keys", c.env], ["audit"]];
    case "schedule":
      return [["schedule"], ["audit"]];
    default:
      return [[]]; // resync: everything
  }
}
