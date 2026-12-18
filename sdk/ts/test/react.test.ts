// @vitest-environment jsdom
import { act, cleanup, render, screen } from "@testing-library/react";
import { createElement, type ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { createClient, type FlagClient } from "../src/client";
import { FlagProvider, useFlag, useFlagDetail, useFlagsReady } from "../src/react";
import type { EvalContext, Flag, Ruleset } from "../src/types";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
afterEach(cleanup);

const flag = (key: string, enabled: boolean, version = 1): Flag =>
  ({
    key,
    version,
    enabled,
    variations: [{ value: "blue" }, { value: "green" }],
    offVariation: 0,
    fallthrough: { variation: 1 },
    targets: [{ variation: 0, values: ["vip"] }],
    rules: [],
    prerequisites: [],
    salt: key,
  }) as unknown as Flag;

const ruleset = (enabled: boolean, version = 1): Ruleset => ({ environment: "dev", version, flags: { color: flag("color", enabled, version) }, segments: {} });

const clients: FlagClient[] = [];
afterEach(async () => {
  await Promise.all(clients.splice(0).map((c) => c.close()));
});

/** A client streaming from a fake server whose events the test sends. */
async function liveClient(bootstrap?: Ruleset) {
  let ctrl: ReadableStreamDefaultController<Uint8Array> | null = null;
  const fetchMock = async (input: RequestInfo | URL, init?: RequestInit) => {
    if (String(input).endsWith("/sdk/v1/stream")) {
      const body = new ReadableStream<Uint8Array>({
        start: (c) => {
          ctrl = c;
          init?.signal?.addEventListener("abort", () => c.error(new DOMException("aborted", "AbortError")), { once: true });
        },
      });
      return new Response(body, { status: 200, headers: { "Content-Type": "text/event-stream" } });
    }
    return new Response("unavailable", { status: 503 });
  };
  const c = createClient({ baseUrl: "http://flags.test", sdkKey: "k", bootstrap, fetch: fetchMock as typeof fetch, logger: { warn: () => {}, error: () => {} } });
  clients.push(c);
  await vi.waitFor(() => expect(ctrl).not.toBeNull());
  const push = async (name: string, data: unknown) => {
    await act(async () => {
      ctrl!.enqueue(new TextEncoder().encode(`event: ${name}\ndata: ${JSON.stringify(data)}\n\n`));
      await new Promise((r) => setTimeout(r, 20));
    });
  };
  return { c, push };
}

function Color({ ctx }: { ctx?: EvalContext }) {
  const v = useFlag("color", "none", ctx);
  const d = useFlagDetail("color", ctx);
  const ready = useFlagsReady();
  return createElement("p", { "data-testid": "out" }, `${ready ? "ready" : "loading"}:${v}:${d.reason.kind}`);
}

const wrap = (c: FlagClient, children: ReactNode, key = "u1") => createElement(FlagProvider, { client: c, context: { key } }, children);

describe("react bindings", () => {
  it("renders the default until a ruleset exists, then re-renders on live updates", async () => {
    const { c, push } = await liveClient();
    render(wrap(c, createElement(Color)));
    expect(screen.getByTestId("out").textContent).toBe("loading:none:ERROR");
    await push("put", ruleset(false));
    expect(screen.getByTestId("out").textContent).toBe("ready:blue:OFF");
    await push("patch", { kind: "flag", key: "color", version: 2, data: flag("color", true, 2) });
    expect(screen.getByTestId("out").textContent).toBe("ready:green:FALLTHROUGH");
    // A stale patch changes nothing.
    await push("patch", { kind: "flag", key: "color", version: 1, data: flag("color", false, 1) });
    expect(screen.getByTestId("out").textContent).toBe("ready:green:FALLTHROUGH");
  });

  it("uses the provider context, or an explicit one per hook", async () => {
    const { c } = await liveClient(ruleset(true));
    render(wrap(c, [createElement(Color, { key: "a" }), createElement(Color, { key: "b", ctx: { key: "vip" } })]));
    const outs = screen.getAllByTestId("out").map((e) => e.textContent);
    expect(outs).toEqual(["ready:green:FALLTHROUGH", "ready:blue:TARGET_MATCH"]);
  });

  it("returns the default when the flag's type does not match it", async () => {
    const { c } = await liveClient(ruleset(true));
    function Typed() {
      return createElement("p", { "data-testid": "out" }, String(useFlag("color", false)));
    }
    render(wrap(c, createElement(Typed)));
    expect(screen.getByTestId("out").textContent).toBe("false");
  });

  it("throws a helpful error outside a provider", () => {
    const err = console.error;
    console.error = () => {};
    try {
      expect(() => render(createElement(Color))).toThrow(/inside <FlagProvider>/);
    } finally {
      console.error = err;
    }
  });
});
