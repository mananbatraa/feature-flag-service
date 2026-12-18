import { afterEach, describe, expect, it, vi } from "vitest";
import { createClient, RateLimitedError, readSSE, UnauthorizedError, type Flag, type FlagClient, type Ruleset } from "../src/index.js";

const encoder = new TextEncoder();
const quiet = { warn: () => {}, error: () => {} };

const flag = (key: string, enabled: boolean, version: number): Flag => ({
  key,
  kind: "boolean",
  variations: [{ value: true }, { value: false }],
  enabled,
  offVariation: 1,
  fallthrough: { variation: 0 },
  salt: "s",
  version,
});

const ruleset = (version: number, flags: Flag[]): Ruleset => ({
  environment: "dev",
  version,
  flags: Object.fromEntries(flags.map((f) => [f.key, f])),
  segments: {},
});

/** A fake server: each /stream request gets a fresh controllable stream. */
class FakeServer {
  streams: ReadableStreamDefaultController<Uint8Array>[] = [];
  requests: { url: string; auth: string | null }[] = [];
  status = 200;
  headers: Record<string, string> = {};
  ruleset: Ruleset = ruleset(1, [flag("f", false, 1)]);

  fetch: typeof fetch = async (input, init) => {
    const url = String(input);
    const headers = new Headers(init?.headers);
    this.requests.push({ url, auth: headers.get("authorization") });
    if (this.status !== 200) return new Response("nope", { status: this.status, headers: this.headers });
    if (url.endsWith("/sdk/v1/ruleset")) return Response.json(this.ruleset);
    const body = new ReadableStream<Uint8Array>({
      start: (c) => {
        this.streams.push(c);
        init?.signal?.addEventListener("abort", () => {
          try {
            c.error(new DOMException("aborted", "AbortError"));
          } catch {
            /* already closed */
          }
        });
      },
    });
    return new Response(body, { headers: { "Content-Type": "text/event-stream" } });
  };

  send(event: string, data: unknown, i = this.streams.length - 1) {
    this.streams[i]!.enqueue(encoder.encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`));
  }

  comment(i = this.streams.length - 1) {
    this.streams[i]!.enqueue(encoder.encode(": ping\n\n"));
  }

  drop(i = this.streams.length - 1) {
    this.streams[i]!.close();
  }
}

const until = async (cond: () => boolean, what: string) => {
  const deadline = Date.now() + 3000;
  while (!cond()) {
    if (Date.now() > deadline) throw new Error(`timed out waiting for ${what}`);
    await new Promise((r) => setTimeout(r, 2));
  }
};

let clients: FlagClient[] = [];
afterEach(async () => {
  await Promise.all(clients.map((c) => c.close()));
  clients = [];
});

const start = (srv: FakeServer, extra: Partial<Parameters<typeof createClient>[0]> = {}) => {
  const c = createClient({ baseUrl: "http://flags.test/", sdkKey: "ffsdk_abc", fetch: srv.fetch, logger: quiet, initialBackoffMs: 5, maxBackoffMs: 20, ...extra });
  clients.push(c);
  return c;
};

describe("FlagClient", () => {
  it("initializes from the stream and applies patches in version order", async () => {
    const srv = new FakeServer();
    const c = start(srv);
    expect(c.boolVariation("f", { key: "u" }, true)).toBe(true); // default before init
    await until(() => srv.streams.length === 1, "stream request");
    expect(srv.requests[0]).toEqual({ url: "http://flags.test/sdk/v1/stream", auth: "Bearer ffsdk_abc" });

    srv.send("put", ruleset(3, [flag("f", false, 3)]));
    await c.waitForInitialization(1000);
    expect(c.boolVariation("f", { key: "u" }, true)).toBe(false);

    const seen: string[] = [];
    c.onChange((ev) => seen.push(`${ev.kind}:${ev.key ?? ""}:${ev.version}`));
    srv.send("patch", { kind: "flag", key: "f", version: 5, data: flag("f", true, 5) });
    srv.send("patch", { kind: "flag", key: "f", version: 4, data: flag("f", false, 4) }); // stale
    srv.send("patch", { kind: "segment", key: "s", version: 6, data: { key: "s", included: ["u"], salt: "", version: 6 } });
    await until(() => seen.length === 2, "patches");
    expect(c.boolVariation("f", { key: "u" }, false)).toBe(true);
    expect(c.snapshot?.version).toBe(6);
    expect(seen).toEqual(["flag:f:5", "segment:s:6"]);

    srv.send("delete", { kind: "flag", key: "f", version: 7 });
    await until(() => seen.length === 3, "delete");
    expect(c.variationDetail("f", { key: "u" }).reason.errorKind).toBe("FLAG_NOT_FOUND");
  });

  it("serves typed variations and defaults on type mismatch", async () => {
    const srv = new FakeServer();
    srv.ruleset = {
      environment: "dev",
      version: 1,
      segments: {},
      flags: {
        s: { ...flag("s", true, 1), kind: "string", variations: [{ value: "a" }, { value: "b" }] },
        n: { ...flag("n", true, 1), kind: "number", variations: [{ value: 42 }, { value: 0 }] },
        j: { ...flag("j", true, 1), kind: "json", variations: [{ value: { limit: 5 } }, { value: null }] },
      },
    };
    const c = start(srv);
    await until(() => srv.streams.length === 1, "stream");
    srv.send("put", srv.ruleset);
    await c.waitForInitialization(1000);
    const u = { key: "u" };
    expect(c.stringVariation("s", u, "x")).toBe("a");
    expect(c.numberVariation("n", u, 0)).toBe(42);
    expect(c.jsonVariation("j", u, {})).toEqual({ limit: 5 });
    expect(c.boolVariation("s", u, true)).toBe(true);
    expect(c.numberVariation("missing", u, 7)).toBe(7);
    expect(c.allFlags(u)).toEqual({ s: "a", n: 42, j: { limit: 5 } });
  });

  it("reconnects after the stream drops and keeps serving the last ruleset", async () => {
    const srv = new FakeServer();
    const c = start(srv);
    await until(() => srv.streams.length === 1, "stream");
    srv.send("put", ruleset(1, [flag("f", true, 1)]));
    await c.waitForInitialization(1000);
    srv.drop();
    expect(c.boolVariation("f", { key: "u" }, false)).toBe(true);
    await until(() => srv.streams.length === 2, "reconnect");
    srv.send("put", ruleset(2, [flag("f", false, 2)]));
    await until(() => c.snapshot?.version === 2, "second put");
    expect(c.boolVariation("f", { key: "u" }, true)).toBe(false);
  });

  it("reconnects when the stream goes silent", async () => {
    const srv = new FakeServer();
    const c = start(srv, { readTimeoutMs: 40 });
    await until(() => srv.streams.length === 1, "stream");
    srv.send("put", ruleset(1, []));
    await c.waitForInitialization(1000);
    // Heartbeats keep it alive...
    for (let i = 0; i < 4; i++) {
      await new Promise((r) => setTimeout(r, 20));
      srv.comment(0);
    }
    expect(srv.streams.length).toBe(1);
    // ...silence does not.
    await until(() => srv.streams.length >= 2, "idle reconnect");
  });

  it("falls back to polling the ruleset while the stream is failing", async () => {
    const srv = new FakeServer();
    let streamCalls = 0;
    const inner = srv.fetch;
    srv.fetch = async (input, init) => {
      if (String(input).endsWith("/stream") && streamCalls++ === 0) return new Response("boom", { status: 502 });
      return inner(input, init);
    };
    const c = start(srv);
    await c.waitForInitialization(1000);
    expect(srv.requests.some((r) => r.url.endsWith("/sdk/v1/ruleset"))).toBe(true);
    expect(c.snapshot?.version).toBe(1);
  });

  it("stops on an unauthorized key", async () => {
    const srv = new FakeServer();
    srv.status = 401;
    const c = start(srv);
    await expect(c.waitForInitialization(1000)).rejects.toBeInstanceOf(UnauthorizedError);
    const n = srv.requests.length;
    await new Promise((r) => setTimeout(r, 50));
    expect(srv.requests.length).toBe(n);
    expect(c.error).toBeInstanceOf(UnauthorizedError);
  });

  it("waits as long as Retry-After says when rate limited", async () => {
    const srv = new FakeServer();
    srv.status = 429;
    srv.headers = { "Retry-After": "30" };
    const c = start(srv); // backoff alone would retry every 5-20ms
    await until(() => c.error !== null, "first attempt");
    expect(c.error).toBeInstanceOf(RateLimitedError);
    expect((c.error as RateLimitedError).retryAfterMs).toBe(30_000);
    await new Promise((r) => setTimeout(r, 100));
    expect(srv.requests.length).toBeLessThanOrEqual(2); // one stream attempt + one fallback fetch
  });

  it("times out initialization", async () => {
    const srv = new FakeServer();
    const c = start(srv);
    await expect(c.waitForInitialization(20)).rejects.toThrow(/not initialized after 20ms/);
  });

  it("starts from a bootstrap or cached ruleset and writes the cache", async () => {
    const srv = new FakeServer();
    const boot = start(srv, { bootstrap: ruleset(1, [flag("f", true, 1)]) });
    expect(boot.boolVariation("f", { key: "u" }, false)).toBe(true);

    const store = new Map<string, string>([["rs", JSON.stringify(ruleset(9, [flag("g", true, 9)]))]]);
    const cache = { get: () => store.get("rs") ?? null, set: vi.fn((v: string) => void store.set("rs", v)) };
    const srv2 = new FakeServer();
    const c = start(srv2, { cache });
    await c.waitForInitialization(1000);
    expect(c.boolVariation("g", { key: "u" }, false)).toBe(true);
    await until(() => srv2.streams.length === 1, "stream");
    srv2.send("put", ruleset(10, [flag("g", false, 10)]));
    await until(() => cache.set.mock.calls.length > 0, "cache write");
    expect((JSON.parse(store.get("rs")!) as Ruleset).version).toBe(10);
  });
});

describe("readSSE", () => {
  it("handles CRLF, multi-line data, chunk splits and comments", async () => {
    const text = ": hi\r\nevent: put\r\ndata: {\"a\":\r\ndata: 1}\r\n\r\nevent: patch\ndata: x\n\n";
    const body = new ReadableStream<Uint8Array>({
      start(c) {
        for (let i = 0; i < text.length; i += 3) c.enqueue(encoder.encode(text.slice(i, i + 3)));
        c.close();
      },
    });
    const out = [];
    for await (const m of readSSE(body)) out.push(m);
    expect(out).toEqual([
      { event: "comment", data: "" },
      { event: "put", data: '{"a":\n1}' },
      { event: "patch", data: "x" },
    ]);
  });
});
