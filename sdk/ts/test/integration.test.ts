/**
 * Runs against a real server when FFS_URL and FFS_ADMIN_TOKEN are set (CI
 * starts one): proves the SDK and the Go server agree on the wire format and
 * that changes made through the admin API reach the SDK over SSE.
 */
import { afterAll, describe, expect, it, vi } from "vitest";
import { createClient, type FlagClient } from "../src/index.js";

const url = process.env.FFS_URL;
const token = process.env.FFS_ADMIN_TOKEN;

async function admin<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(url + path, {
    method,
    headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await res.text();
  if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${text}`);
  return (text ? JSON.parse(text) : undefined) as T;
}

const until = async (cond: () => boolean, what: string) => {
  const deadline = Date.now() + 5000;
  while (!cond()) {
    if (Date.now() > deadline) throw new Error(`timed out waiting for ${what}`);
    await new Promise((r) => setTimeout(r, 10));
  }
};

describe.skipIf(!url || !token)("against a live server", () => {
  let client: FlagClient | undefined;
  afterAll(() => client?.close());

  it("receives live updates and evaluates like the server", async () => {
    const key = `ts-int-${Date.now()}`;
    const { secret } = await admin<{ secret: string }>("POST", "/api/v1/environments/development/keys", { name: "ts integration" });
    await admin("POST", "/api/v1/flags", { key, kind: "string", variations: [{ value: "control" }, { value: "treatment" }] });

    client = createClient({ baseUrl: url!, sdkKey: secret, logger: { warn: () => {}, error: () => {} } });
    await client.waitForInitialization(5000);
    const ctx = { key: "user-1", attributes: { plan: "pro" } };
    expect(client.stringVariation(key, ctx, "default")).toBe("treatment"); // off variation = last

    const flag = await admin<{ environments: Record<string, { version: number }> }>("GET", `/api/v1/flags/${key}`);
    await admin("PUT", `/api/v1/flags/${key}/environments/development`, {
      enabled: true,
      offVariation: 1,
      version: flag.environments.development!.version,
      fallthrough: { rollout: { variations: [{ variation: 0, weight: 50000 }, { variation: 1, weight: 50000 }] } },
      rules: [{ id: "pro", clauses: [{ attribute: "plan", op: "in", values: ["pro"] }], serve: { variation: 0 } }],
    });
    await until(() => client!.variationDetail(key, ctx).reason.kind === "RULE_MATCH", "rule to arrive");
    expect(client.stringVariation(key, ctx, "default")).toBe("control");

    // Local evaluation agrees with server-side evaluation for many users.
    const users = Array.from({ length: 200 }, (_, i) => ({ key: `u-${i}`, attributes: { plan: i % 7 === 0 ? "pro" : "free" } }));
    for (const u of users) {
      const server = await admin<{ results: Record<string, unknown> }>("POST", "/api/v1/environments/development/evaluate", { context: u, flags: [key] });
      expect(client.variationDetail(key, u)).toEqual(server.results[key]);
    }

    // What the SDK served shows up as usage on the server.
    await client.close();
    const usage = async () => (await admin<{ environments: Record<string, { total: number }> }>("GET", `/api/v1/flags/${key}/usage`)).environments.development!.total;
    await vi.waitFor(async () => expect(await usage()).toBeGreaterThanOrEqual(users.length), { timeout: 5000 });
  });
});
