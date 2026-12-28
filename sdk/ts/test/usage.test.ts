import { afterEach, describe, expect, it, vi } from "vitest";
import { createClient, type FlagClient, type Ruleset } from "../src/index.js";
import type { UsageCount } from "../src/usage.js";

const bool = { kind: "boolean" as const, variations: [{ value: true }, { value: false }], offVariation: 1, fallthrough: { variation: 0 }, salt: "s", version: 1 };
const ruleset: Ruleset = {
  environment: "dev",
  version: 1,
  flags: { on: { ...bool, key: "on", enabled: true }, off: { ...bool, key: "off", enabled: false }, old: { ...bool, key: "old", enabled: true, archived: true } },
  segments: {},
};
const user = { key: "u" };
const quiet = { warn: () => {}, error: () => {} };

/** Accepts streams (which stay silent) and records usage reports. */
function usageServer(respond: (n: number) => number | Promise<number> = () => 202) {
  const reports: { counts: UsageCount[]; keepalive?: boolean }[] = [];
  const accepted = new Map<string, number>();
  const fetchFn: typeof fetch = async (input, init) => {
    if (!String(input).endsWith("/sdk/v1/usage")) {
      return new Response(new ReadableStream({ start: (c) => init?.signal?.addEventListener("abort", () => c.error(new Error("aborted"))) }));
    }
    const { counts } = JSON.parse(String(init!.body)) as { counts: UsageCount[] };
    reports.push({ counts, keepalive: init!.keepalive });
    const status = await respond(reports.length);
    if (status === 0) throw new TypeError("network down");
    if (status === 202) for (const c of counts) accepted.set(`${c.flag}/${c.variation}`, (accepted.get(`${c.flag}/${c.variation}`) ?? 0) + c.count);
    return new Response(null, { status });
  };
  return { reports, accepted, fetch: fetchFn };
}

let client: FlagClient | undefined;
afterEach(async () => {
  await client?.close();
  client = undefined;
  vi.unstubAllGlobals();
});

const start = (srv: { fetch: typeof fetch }, opts: { usageIntervalMs?: number; disableUsage?: boolean } = {}) =>
  (client = createClient({ baseUrl: "http://x", sdkKey: "k", bootstrap: ruleset, fetch: srv.fetch, logger: quiet, ...opts }));

describe("usage reports", () => {
  it("counts what each flag served and reports the rest on close", async () => {
    const srv = usageServer();
    const c = start(srv);
    for (let i = 0; i < 3; i++) c.boolVariation("on", user, false);
    c.variationDetail("off", user);
    c.stringVariation("on", user, "x"); // wrong type: the caller gets its default
    c.boolVariation("old", user, false); // archived, but still in the code
    c.boolVariation("missing", user, false);
    c.boolVariation("toString", user, false); // not an own property of flags
    c.allFlags(user);
    await c.close();
    expect(srv.reports).toHaveLength(1);
    expect(Object.fromEntries(srv.accepted)).toEqual({ "on/0": 3, "off/1": 1, "on/null": 1, "old/null": 1 });
  });

  it("keeps counts until the server accepts them", async () => {
    const srv = usageServer((n) => [0, 0, 503, 429][n] ?? 202);
    const c = start(srv, { usageIntervalMs: 5 });
    for (let i = 0; i < 10; i++) c.boolVariation("on", user, false);
    await vi.waitFor(() => expect(srv.accepted.get("on/0")).toBe(10));
    expect(srv.reports).toHaveLength(4);
  });

  it("does not resend a report that close() finds in flight", async () => {
    let release!: () => void;
    const srv = usageServer(() => new Promise((r) => (release = () => r(202))));
    const c = start(srv, { usageIntervalMs: 5 });
    c.boolVariation("on", user, false);
    await vi.waitFor(() => expect(srv.reports).toHaveLength(1));
    const closed = c.close();
    release();
    await closed;
    expect(srv.reports).toHaveLength(1);
    expect(srv.accepted.get("on/0")).toBe(1);
  });

  it("splits large reports", async () => {
    const srv = usageServer();
    const flags = Object.fromEntries(Array.from({ length: 2500 }, (_, i) => [`f${i}`, { ...bool, key: `f${i}`, enabled: true }]));
    const c = (client = createClient({ baseUrl: "http://x", sdkKey: "k", bootstrap: { ...ruleset, flags }, fetch: srv.fetch, logger: quiet }));
    for (const k of Object.keys(flags)) c.boolVariation(k, user, false);
    await c.close();
    expect(srv.reports.map((r) => r.counts.length)).toEqual([2000, 500]);
  });

  it("stops for good when the server has no usage endpoint", async () => {
    const srv = usageServer(() => 404);
    const c = start(srv, { usageIntervalMs: 5 });
    c.boolVariation("on", user, false);
    await vi.waitFor(() => expect(srv.reports).toHaveLength(1));
    await new Promise((r) => setTimeout(r, 30));
    c.boolVariation("on", user, false);
    await c.close();
    expect(srv.reports).toHaveLength(1);
  });

  it("can be turned off", async () => {
    const srv = usageServer();
    const c = start(srv, { usageIntervalMs: 5, disableUsage: true });
    c.boolVariation("on", user, false);
    await c.close();
    expect(srv.reports).toHaveLength(0);
  });

  it("reports with keepalive when the page is hidden", async () => {
    const doc = Object.assign(new EventTarget(), { visibilityState: "visible" });
    vi.stubGlobal("document", doc);
    const srv = usageServer();
    const c = start(srv);
    c.boolVariation("on", user, false);
    doc.dispatchEvent(new Event("visibilitychange"));
    expect(srv.reports).toHaveLength(0); // became visible
    doc.visibilityState = "hidden";
    doc.dispatchEvent(new Event("visibilitychange"));
    await vi.waitFor(() => expect(srv.accepted.get("on/0")).toBe(1));
    expect(srv.reports[0]!.keepalive).toBe(true);
  });
});
