import { describe, expect, it, vi } from "vitest";
import { readSSE, staleKeys, watchChanges, type ChangeNotice, type LiveStatus } from "../src/api/events";

const enc = new TextEncoder();

function streamOf(chunks: string[], keepOpen = false) {
  return new ReadableStream<Uint8Array>({
    start(c) {
      for (const ch of chunks) c.enqueue(enc.encode(ch));
      if (!keepOpen) c.close();
    },
  });
}

describe("readSSE", () => {
  it("parses events split across chunks, CRLF, comments and multi-line data", async () => {
    const got: [string, string][] = [];
    await readSSE(streamOf(["retry: 1000\n\nevent: rea", "dy\ndata: {}\n\n: ping\n\n", "event: change\r\ndata: a\r\ndata: b\r\n\r\n", "data: plain\n\n"]), (n, d) => got.push([n, d]));
    expect(got).toEqual([
      ["ready", "{}"],
      ["change", "a\nb"],
      ["message", "plain"],
    ]);
  });

  it("decodes multi-byte characters split between chunks", async () => {
    const bytes = enc.encode('event: change\ndata: {"key":"café"}\n\n');
    const cut = bytes.indexOf(0xc3) + 1; // inside the two-byte "é"
    const body = new ReadableStream<Uint8Array>({
      start(c) {
        c.enqueue(bytes.slice(0, cut));
        c.enqueue(bytes.slice(cut));
        c.close();
      },
    });
    const got: string[] = [];
    await readSSE(body, (_, d) => got.push(d));
    expect(got).toEqual(['{"key":"café"}']);
  });
});

describe("watchChanges", () => {
  const change: ChangeNotice = { env: "dev", kind: "flag", key: "f", envVersion: 3 };

  it("reports ready and changes, sends the token, and reconnects after the stream ends", async () => {
    const ctl = new AbortController();
    const statuses: LiveStatus[] = [];
    const changes: ChangeNotice[] = [];
    let readies = 0;
    const fetchMock = vi.fn(async (_url: RequestInfo | URL, init?: RequestInit) => {
      expect(new Headers(init?.headers).get("authorization")).toBe("Bearer tok");
      if (fetchMock.mock.calls.length === 1) return new Response(streamOf(["event: ready\ndata: {}\n\n", `event: change\ndata: ${JSON.stringify(change)}\n\n`, "event: change\ndata: not json\n\n"]));
      if (fetchMock.mock.calls.length === 2) return new Response("boom", { status: 503 });
      ctl.abort();
      throw new DOMException("aborted", "AbortError");
    });
    await watchChanges({ token: "tok", signal: ctl.signal, fetch: fetchMock as typeof fetch, minDelay: 1, maxDelay: 2, onReady: () => readies++, onChange: (c) => changes.push(c), onStatus: (s) => statuses.push(s) });
    expect(readies).toBe(1);
    expect(changes).toEqual([change]);
    expect(fetchMock).toHaveBeenCalledTimes(3);
    expect(statuses.slice(0, 4)).toEqual(["connecting", "live", "offline", "connecting"]);
  });

  it("gives up (falls back to polling) when the endpoint is missing or the token is rejected", async () => {
    for (const status of [401, 404]) {
      const statuses: LiveStatus[] = [];
      const fetchMock = vi.fn(async () => new Response("{}", { status }));
      await watchChanges({ token: "t", signal: new AbortController().signal, fetch: fetchMock as typeof fetch, minDelay: 1, onReady: () => {}, onChange: () => {}, onStatus: (s) => statuses.push(s) });
      expect(fetchMock).toHaveBeenCalledTimes(1);
      expect(statuses).toEqual(["connecting", "offline"]);
    }
  });

  it("stops promptly when aborted during the backoff sleep", async () => {
    const ctl = new AbortController();
    const fetchMock = vi.fn(async () => {
      setTimeout(() => ctl.abort(), 5);
      return new Response("down", { status: 502 });
    });
    const t0 = Date.now();
    await watchChanges({ token: "t", signal: ctl.signal, fetch: fetchMock as typeof fetch, minDelay: 60_000, onReady: () => {}, onChange: () => {}, onStatus: () => {} });
    expect(Date.now() - t0).toBeLessThan(1000);
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
});

describe("staleKeys", () => {
  it("maps each change kind to the queries that show it", () => {
    expect(staleKeys({ env: "dev", kind: "flag", key: "f", envVersion: 1 })).toEqual([["flags"], ["flag", "f"], ["audit"]]);
    expect(staleKeys({ env: "dev", kind: "segment", key: "s", envVersion: 1 })).toEqual([["segments", "dev"], ["audit"]]);
    expect(staleKeys({ env: "prod", kind: "apikey", key: "k", envVersion: 0 })).toEqual([["keys", "prod"], ["audit"]]);
    expect(staleKeys({ env: "", kind: "resync", key: "", envVersion: 0 })).toEqual([[]]);
  });
});
