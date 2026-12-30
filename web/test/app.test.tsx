import { QueryClient } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "../src/App";
import type { EnvConfig, Flag, FlagUsageSummary, ScheduledChange } from "../src/api/types";

const TOKEN = "good-token-0123456789";

const cfg = (over: Partial<EnvConfig> = {}): EnvConfig => ({
  enabled: false,
  offVariation: 1,
  fallthrough: { variation: 0 },
  targets: [],
  rules: [],
  prerequisites: [],
  salt: "s",
  version: 1,
  updatedAt: new Date().toISOString(),
  ...over,
});

/** A tiny in-memory fake of the admin API. */
function fakeServer() {
  const flags: Record<string, Flag> = {
    "new-checkout": {
      key: "new-checkout",
      name: "New checkout",
      description: "",
      kind: "boolean",
      variations: [{ value: true, name: "On" }, { value: false, name: "Off" }],
      tags: ["web"],
      archived: false,
      createdAt: "",
      updatedAt: "",
      environments: { development: cfg(), production: cfg() },
    },
  };
  // Usage per flag; anything not listed was never evaluated and is new.
  const usage: Record<string, Partial<FlagUsageSummary>> = {};
  const usageOf = (flag: string): FlagUsageSummary => ({ flag, status: "new", total: 0, lastEvaluatedAt: null, variations: [], ...usage[flag] });
  const calls: { method: string; path: string; body: unknown }[] = [];
  const envs = [
    { key: "development", name: "Development", color: "#3b82f6", version: 1, createdAt: "" },
    { key: "production", name: "Production", color: "#ef4444", version: 1, createdAt: "" },
  ];
  const schedule: ScheduledChange[] = [];
  let liveEvents = false;
  let pushEvent: ((name: string, data: unknown) => void) | null = null;
  let nextPut: { status: number; body: unknown } | null = null;
  const json = (status: number, body: unknown) => new Response(body === undefined ? null : JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), "http://x");
    const method = init?.method ?? "GET";
    const body = init?.body ? JSON.parse(String(init.body)) : undefined;
    calls.push({ method, path: url.pathname, body });
    const auth = new Headers(init?.headers).get("authorization");
    if (auth !== `Bearer ${TOKEN}`) return json(401, { error: { code: "unauthorized", message: "a valid admin token is required" } });
    const p = url.pathname;
    let m: RegExpMatchArray | null;
    if (p === "/api/v1/me") return json(200, { actor: "alice" });
    if (p === "/api/v1/environments" && method === "POST") {
      const e = { key: body.key, name: body.name, color: body.color, version: 1, createdAt: "" };
      envs.push(e);
      for (const f of Object.values(flags)) f.environments[e.key] = cfg();
      return json(201, e);
    }
    if (p === "/api/v1/environments") return json(200, { items: envs });
    if (p === "/api/v1/events") {
      if (!liveEvents) return json(404, { error: { code: "not_found", message: "no such endpoint" } });
      const stream = new ReadableStream<Uint8Array>({
        start(c) {
          pushEvent = (name, data) => c.enqueue(new TextEncoder().encode(`event: ${name}\ndata: ${JSON.stringify(data)}\n\n`));
          pushEvent("ready", {});
        },
      });
      return new Response(stream, { status: 200, headers: { "Content-Type": "text/event-stream" } });
    }
    if (p === "/api/v1/flags" && method === "GET") return json(200, { items: Object.values(flags).filter((f) => f.archived === (url.searchParams.get("archived") === "true")) });
    if (p === "/api/v1/flags" && method === "POST") {
      const f: Flag = { key: body.key, name: body.name || body.key, description: "", kind: body.kind, variations: body.variations ?? [{ value: true }, { value: false }], tags: body.tags, archived: false, createdAt: "", updatedAt: "", environments: { development: cfg(), production: cfg() } };
      flags[f.key] = f;
      return json(201, f);
    }
    if ((m = p.match(/^\/api\/v1\/flags\/([^/]+)$/))) return flags[m[1]!] ? json(200, flags[m[1]!]) : json(404, { error: { code: "not_found", message: "not found" } });
    if ((m = p.match(/^\/api\/v1\/flags\/([^/]+)\/environments\/([^/]+)\/toggle$/))) {
      const c = flags[m[1]!]!.environments[m[2]!]!;
      Object.assign(c, { enabled: body.enabled, version: c.version + 1 });
      return json(200, c);
    }
    if ((m = p.match(/^\/api\/v1\/flags\/([^/]+)\/environments\/([^/]+)$/)) && method === "PUT") {
      if (nextPut) {
        const r = nextPut;
        nextPut = null;
        return json(r.status, r.body);
      }
      const c = flags[m[1]!]!.environments;
      const { comment: _comment, ...rest } = body;
      void _comment;
      c[m[2]!] = { ...c[m[2]!]!, ...rest, version: body.version + 1 };
      return json(200, c[m[2]!]);
    }
    if (p.match(/^\/api\/v1\/environments\/[^/]+\/usage$/)) return json(200, { environment: "", days: 7, reportingSince: null, items: Object.keys(flags).map(usageOf) });
    if ((m = p.match(/^\/api\/v1\/flags\/([^/]+)\/usage$/))) {
      const days = Number(url.searchParams.get("days"));
      const u = usageOf(m[1]!);
      const series = Array.from({ length: days }, (_, i) => ({ start: new Date(Date.UTC(2026, 11, 1 + i)).toISOString(), counts: i === days - 1 ? u.variations : [] }));
      return json(200, { days, interval: "day", environments: { development: { ...u, series }, production: { ...usageOf(""), series } } });
    }
    if ((m = p.match(/^\/api\/v1\/flags\/([^/]+)\/environments\/([^/]+)\/schedule$/))) {
      const c: ScheduledChange = { id: `sch_${schedule.length + 1}`, flag: m[1]!, env: m[2]!, status: "pending", createdBy: "alice", createdAt: "", ...body };
      schedule.push(c);
      return json(201, c);
    }
    if ((m = p.match(/^\/api\/v1\/flags\/([^/]+)\/schedule\/([^/]+)$/)) && method === "DELETE") {
      schedule.find((c) => c.id === m![2])!.status = "cancelled";
      return json(204, undefined);
    }
    if (p.match(/^\/api\/v1\/flags\/[^/]+\/schedule$/)) return json(200, { pending: schedule.filter((c) => c.status === "pending"), finished: schedule.filter((c) => c.status !== "pending") });
    if ((m = p.match(/^\/api\/v1\/environments\/([^/]+)\/schedule$/))) return json(200, { items: schedule.filter((c) => c.status === "pending" && c.env === m![1]) });
    if (p.match(/\/segments$/)) return json(200, { items: [{ key: "beta", name: "Beta", included: [], excluded: [], rules: [], salt: "", version: 1, env: "development", createdAt: "", updatedAt: "" }] });
    if (p.match(/\/keys$/) && method === "POST") return json(201, { id: "key_1", env: "development", name: body.name, prefix: "ffsdk_abcdef", createdAt: new Date().toISOString(), secret: "ffsdk_abcdef_SECRET" });
    if (p.match(/\/keys$/)) return json(200, { items: [] });
    if (p === "/api/v1/audit") return json(200, { items: [], nextBefore: "" });
    return json(404, { error: { code: "not_found", message: "no such endpoint " + p } });
  });
  return {
    flags,
    usage,
    schedule,
    envs,
    calls,
    fetchMock,
    failNextPut: (status: number, body: unknown) => (nextPut = { status, body }),
    enableLive: () => (liveEvents = true),
    push: (name: string, data: unknown) => {
      if (!pushEvent) throw new Error("no events stream open");
      pushEvent(name, data);
    },
    streamOpen: () => pushEvent !== null,
  };
}

let srv: ReturnType<typeof fakeServer>;

function renderApp(path = "/") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 0, refetchInterval: false } } });
  return render(<App client={client} initialPath={path} />);
}

beforeEach(() => {
  srv = fakeServer();
  vi.stubGlobal("fetch", srv.fetchMock);
});

describe("dashboard", () => {
  it("rejects a bad token and accepts a good one", async () => {
    const user = userEvent.setup();
    renderApp();
    await user.type(screen.getByLabelText("Admin token"), "wrong");
    await user.click(screen.getByRole("button", { name: "Sign in" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("not accepted");
    await user.clear(screen.getByLabelText("Admin token"));
    await user.type(screen.getByLabelText("Admin token"), TOKEN);
    await user.click(screen.getByRole("button", { name: "Sign in" }));
    expect(await screen.findByText("New checkout")).toBeInTheDocument();
    expect(localStorage.getItem("ffs.adminToken")).toBe(TOKEN);
    expect(await screen.findByText("alice")).toBeInTheDocument();
  });

  it("toggles a flag in the selected environment", async () => {
    localStorage.setItem("ffs.adminToken", TOKEN);
    const user = userEvent.setup();
    renderApp();
    await screen.findByText("New checkout");
    await user.selectOptions(await screen.findByLabelText("Environment"), "production");
    await user.click(screen.getByRole("switch", { name: "Toggle new-checkout in production" }));
    await waitFor(() => expect(srv.flags["new-checkout"]!.environments.production!.enabled).toBe(true));
    expect(srv.flags["new-checkout"]!.environments.development!.enabled).toBe(false);
    await waitFor(() => expect(screen.getByRole("switch", { name: "Toggle new-checkout in production" })).toHaveAttribute("aria-checked", "true"));
  });

  it("creates a string flag and opens it", async () => {
    localStorage.setItem("ffs.adminToken", TOKEN);
    const user = userEvent.setup();
    renderApp();
    await user.click(await screen.findByRole("button", { name: "New flag" }));
    const dialog = screen.getByRole("dialog", { name: "New flag" });
    await user.type(within(dialog).getByLabelText("Name"), "Banner Text!");
    expect(within(dialog).getByLabelText("Key (used in code)")).toHaveValue("banner-text");
    await user.selectOptions(within(dialog).getByLabelText("Kind"), "string");
    await user.type(within(dialog).getByLabelText("Variation 1"), "hello");
    await user.type(within(dialog).getByLabelText("Variation 2"), "sale");
    await user.click(within(dialog).getByRole("button", { name: "Create flag" }));
    expect(await screen.findByRole("heading", { name: /Banner Text!/ })).toBeInTheDocument();
    const post = srv.calls.find((c) => c.method === "POST" && c.path === "/api/v1/flags");
    expect(post?.body).toMatchObject({ key: "banner-text", kind: "string", variations: [{ value: "hello" }, { value: "sale" }] });
  });

  it("edits targeting: adds a rule and saves the exact PUT body", async () => {
    localStorage.setItem("ffs.adminToken", TOKEN);
    const user = userEvent.setup();
    renderApp("/flags/new-checkout");
    await user.click(await screen.findByRole("button", { name: "+ Add rule" }));
    await user.type(screen.getByLabelText("Attribute 1"), "email");
    await user.selectOptions(screen.getByLabelText("Operator 1"), "endsWith");
    await user.type(screen.getByLabelText("Values 1"), "@example.com");
    await user.selectOptions(screen.getByLabelText("Default rule: serve"), "rollout");
    await user.clear(screen.getByLabelText("Default rule: percent for On"));
    await user.type(screen.getByLabelText("Default rule: percent for On"), "10");
    await user.clear(screen.getByLabelText("Default rule: percent for Off"));
    await user.type(screen.getByLabelText("Default rule: percent for Off"), "90");
    await user.type(screen.getByLabelText("Change comment"), "staff first");
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    expect(await screen.findByText(/Saved\./)).toBeInTheDocument();
    const put = srv.calls.find((c) => c.method === "PUT")!;
    expect(put.path).toBe("/api/v1/flags/new-checkout/environments/development");
    expect(put.body).toMatchObject({
      version: 1,
      comment: "staff first",
      rules: [{ clauses: [{ attribute: "email", op: "endsWith", values: ["@example.com"] }], serve: { variation: 0 } }],
      fallthrough: { rollout: { variations: [{ variation: 0, weight: 10000 }, { variation: 1, weight: 90000 }] } },
    });
  });

  it("schedules a rollout step, lists it, and cancels it", async () => {
    localStorage.setItem("ffs.adminToken", TOKEN);
    const user = userEvent.setup();
    renderApp("/flags/new-checkout");
    await user.click(await screen.findByRole("tab", { name: "Schedule" }));
    expect(await screen.findByText("Nothing is scheduled in development.")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Run at"), { target: { value: "2099-03-01T09:30" } });
    await user.selectOptions(screen.getByLabelText("Scheduled state"), "keep");
    await user.click(screen.getByRole("button", { name: "Schedule change" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("choose something to change");

    await user.click(screen.getByLabelText("Also change the default rule"));
    await user.selectOptions(screen.getByLabelText("Scheduled default rule: serve"), "rollout");
    await user.clear(screen.getByLabelText("Scheduled default rule: percent for On"));
    await user.type(screen.getByLabelText("Scheduled default rule: percent for On"), "10");
    await user.click(screen.getByRole("button", { name: "Schedule change" }));
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("add up to 60%"));
    expect(srv.schedule).toHaveLength(0);
    await user.clear(screen.getByLabelText("Scheduled default rule: percent for Off"));
    await user.type(screen.getByLabelText("Scheduled default rule: percent for Off"), "90");
    await user.selectOptions(screen.getByLabelText("Scheduled state"), "on");
    await user.type(screen.getByLabelText("Schedule comment"), "step 1");
    await user.click(screen.getByRole("button", { name: "Schedule change" }));

    const row = await screen.findByTestId("scheduled-row");
    expect(row).toHaveTextContent("Turn on, default rule: 10% On / 90% Off");
    expect(row).toHaveTextContent("step 1");
    expect(srv.calls.find((c) => c.method === "POST")).toEqual({
      method: "POST",
      path: "/api/v1/flags/new-checkout/environments/development/schedule",
      body: {
        runAt: new Date(2099, 2, 1, 9, 30).toISOString(), // entered in local time
        enabled: true,
        fallthrough: { rollout: { variations: [{ variation: 0, weight: 10000 }, { variation: 1, weight: 90000 }] } },
        comment: "step 1",
      },
    });
    expect(await screen.findByRole("tab", { name: "Schedule (1)" })).toBeInTheDocument();

    await user.click(within(row).getByRole("button", { name: /^Cancel/ }));
    expect(await screen.findByTestId("finished-row")).toHaveTextContent("cancelled");
    expect(screen.queryByTestId("scheduled-row")).not.toBeInTheDocument();
  });

  it("shows each flag's next scheduled change in the list", async () => {
    localStorage.setItem("ffs.adminToken", TOKEN);
    const later = (h: number) => new Date(Date.now() + h * 3600_000 + 60_000).toISOString();
    const base = { flag: "new-checkout", env: "development", status: "pending" as const, createdBy: "alice", createdAt: "" };
    srv.schedule.push({ ...base, id: "a", runAt: later(3), enabled: true }, { ...base, id: "b", runAt: later(9), enabled: false });
    renderApp();
    expect(await screen.findByTestId("next-change")).toHaveTextContent("Turn on in 3h");
  });

  it("blocks invalid percentages before sending, and shows server validation and conflicts", async () => {
    localStorage.setItem("ffs.adminToken", TOKEN);
    const user = userEvent.setup();
    renderApp("/flags/new-checkout");
    await user.selectOptions(await screen.findByLabelText("Default rule: serve"), "rollout");
    await user.clear(screen.getByLabelText("Default rule: percent for On"));
    await user.type(screen.getByLabelText("Default rule: percent for On"), "70");
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("percentages add up to 120%");
    expect(srv.calls.some((c) => c.method === "PUT")).toBe(false);

    await user.clear(screen.getByLabelText("Default rule: percent for Off"));
    await user.type(screen.getByLabelText("Default rule: percent for Off"), "30");
    srv.failNextPut(422, { error: { code: "validation", message: "invalid", problems: [{ field: "rules[0].clauses[0].values[0]", message: "segment ghost does not exist" }] } });
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("segment ghost does not exist");

    srv.failNextPut(409, { error: { code: "stale", message: "changed" } });
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("Someone else changed this"));
  });

  it("shows a new SDK key once", async () => {
    localStorage.setItem("ffs.adminToken", TOKEN);
    const user = userEvent.setup();
    renderApp("/keys");
    await user.type(await screen.findByLabelText("Key name"), "checkout-service");
    await user.click(screen.getByRole("button", { name: "Create key" }));
    expect(await screen.findByTestId("new-secret")).toHaveTextContent("ffsdk_abcdef_SECRET");
    await user.click(screen.getByRole("button", { name: "Done" }));
    expect(screen.queryByText("ffsdk_abcdef_SECRET")).not.toBeInTheDocument();
  });

  it("signs out when the token stops working", async () => {
    localStorage.setItem("ffs.adminToken", "revoked-token");
    renderApp();
    expect(await screen.findByLabelText("Admin token")).toBeInTheDocument();
    expect(localStorage.getItem("ffs.adminToken")).toBeNull();
  });

  it("creates an environment and switches to it", async () => {
    localStorage.setItem("ffs.adminToken", TOKEN);
    const user = userEvent.setup();
    renderApp();
    await screen.findByText("New checkout");
    await user.click(screen.getByRole("button", { name: "New environment" }));
    const dialog = screen.getByRole("dialog", { name: "New environment" });
    await user.type(within(dialog).getByLabelText("Name"), "QA Europe");
    expect(within(dialog).getByLabelText("Key")).toHaveValue("qa-europe");
    await user.click(within(dialog).getByRole("button", { name: "Create environment" }));
    await waitFor(() => expect(screen.getByLabelText("Environment")).toHaveValue("qa-europe"));
    expect(srv.calls.find((c) => c.method === "POST" && c.path === "/api/v1/environments")?.body).toMatchObject({ key: "qa-europe", name: "QA Europe" });
    expect(await screen.findByRole("switch", { name: "Toggle new-checkout in qa-europe" })).toHaveAttribute("aria-checked", "false");
  });

  it("shows changes made elsewhere as soon as the event stream reports them", async () => {
    srv.enableLive();
    localStorage.setItem("ffs.adminToken", TOKEN);
    renderApp();
    await screen.findByText("New checkout");
    expect(await screen.findByRole("status")).toHaveTextContent("Live");
    const sw = () => screen.getByRole("switch", { name: "Toggle new-checkout in development" });
    expect(sw()).toHaveAttribute("aria-checked", "false");
    // Someone else turns the flag on; polling is off in tests, so only the event can refresh the page.
    srv.flags["new-checkout"]!.environments.development!.enabled = true;
    srv.push("change", { env: "development", kind: "flag", key: "new-checkout", envVersion: 2 });
    await waitFor(() => expect(sw()).toHaveAttribute("aria-checked", "true"));
  });

  it("falls back to polling when the event stream is unavailable", async () => {
    localStorage.setItem("ffs.adminToken", TOKEN);
    renderApp();
    await screen.findByText("New checkout");
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("Polling"));
  });

  it("sorts the flag list by column and remembers the choice", async () => {
    srv.flags["api-limits"] = { ...srv.flags["new-checkout"]!, key: "api-limits", name: "API limits", tags: [], environments: { development: cfg({ enabled: true }), production: cfg() } };
    localStorage.setItem("ffs.adminToken", TOKEN);
    const user = userEvent.setup();
    renderApp();
    await screen.findByText("New checkout");
    const names = () => screen.getAllByRole("row").slice(1).map((r) => within(r).getByRole("link").textContent);
    expect(names()).toEqual(["API limits", "New checkout"]);
    expect(screen.getByRole("columnheader", { name: /Flag/ })).toHaveAttribute("aria-sort", "ascending");
    await user.click(screen.getByRole("button", { name: /^Flag/ }));
    expect(names()).toEqual(["New checkout", "API limits"]);
    expect(screen.getByRole("columnheader", { name: /Flag/ })).toHaveAttribute("aria-sort", "descending");
    await user.click(screen.getByRole("button", { name: /^On/ }));
    expect(names()).toEqual(["New checkout", "API limits"]); // off first when ascending
    expect(JSON.parse(localStorage.getItem("ffs.flagSort")!)).toEqual({ by: "status", dir: "asc" });
  });

  it("duplicates a rule below the original and saves with Ctrl+S", async () => {
    srv.flags["new-checkout"]!.environments.development = cfg({
      rules: [{ id: "r1", description: "staff", clauses: [{ attribute: "email", op: "endsWith", values: ["@example.com"] }], serve: { variation: 0 } }],
    });
    localStorage.setItem("ffs.adminToken", TOKEN);
    const user = userEvent.setup();
    renderApp("/flags/new-checkout");
    await user.click(await screen.findByRole("button", { name: "Duplicate rule 1" }));
    expect(screen.getAllByTestId("rule")).toHaveLength(2);
    expect(screen.getByLabelText("Rule 2 description")).toHaveValue("staff (copy)");
    await user.click(screen.getByLabelText("Change comment"));
    await user.keyboard("{Control>}s{/Control}");
    expect(await screen.findByText(/Saved\./)).toBeInTheDocument();
    const put = srv.calls.find((c) => c.method === "PUT")!;
    const rules = (put.body as { rules: { id: string; description: string }[] }).rules;
    expect(rules.map((r) => r.description)).toEqual(["staff", "staff (copy)"]);
    expect(rules[0]!.id).not.toBe(rules[1]!.id);
  });

  it("lists flags that can be removed", async () => {
    const day = 86_400_000;
    const add = (key: string, name: string) => (srv.flags[key] = { ...srv.flags["new-checkout"]!, key, name });
    add("done", "Done");
    add("gone", "Gone");
    srv.usage["new-checkout"] = { status: "active", total: 12_345, lastEvaluatedAt: new Date().toISOString() };
    srv.usage.done = { status: "launched", total: 7, lastEvaluatedAt: new Date().toISOString() };
    srv.usage.gone = { status: "inactive", lastEvaluatedAt: new Date(Date.now() - 40 * day).toISOString() };
    localStorage.setItem("ffs.adminToken", TOKEN);
    const user = userEvent.setup();
    renderApp();
    const row = async (name: string) => (await screen.findByRole("link", { name })).closest("tr")!;
    await waitFor(async () => expect(await row("New checkout")).toHaveTextContent("12.3Kjust now"));
    expect(await row("Done")).toHaveTextContent("7Fully launched");
    expect(await row("Gone")).toHaveTextContent("0Not evaluated40d ago");
    await user.click(screen.getByLabelText("Removal candidates"));
    expect(screen.getAllByRole("row").slice(1).map((r) => within(r).getByRole("link").textContent)).toEqual(["Done", "Gone"]);
  });

  it("charts a flag's usage and warns before archiving it", async () => {
    srv.usage["new-checkout"] = { status: "launched", total: 1500, lastEvaluatedAt: new Date().toISOString(), variations: [{ variation: null, count: 300 }, { variation: 0, count: 1200 }] };
    localStorage.setItem("ffs.adminToken", TOKEN);
    const user = userEvent.setup();
    renderApp("/flags/new-checkout");
    await user.click(await screen.findByRole("tab", { name: "Usage" }));
    expect(await screen.findByRole("heading", { name: "1,500 evaluations in development, last 7 days" })).toBeInTheDocument();
    expect(screen.getByTestId("usage-status")).toHaveTextContent("Fully launched");
    expect(screen.getByText(/Everyone got "On"/)).toBeInTheDocument();
    expect(screen.getAllByTestId("usage-row").map((r) => r.textContent)).toEqual(["On1,20080.0%", "Code default30020.0%"]);
    const bar = screen.getByRole("img", { name: "Dec 7: On 1,200, Code default 300" });
    await user.hover(bar);
    expect(within(bar).getByRole("presentation")).toHaveTextContent("Dec 71,200On300Code default");
    await user.selectOptions(screen.getByLabelText("Time range"), "Last 30 days");
    await waitFor(() => expect(screen.getAllByRole("img", { name: /^(Dec|Jan) \d+:/ })).toHaveLength(30));

    await user.click(screen.getByRole("tab", { name: "Settings" }));
    expect(await screen.findByTestId("still-in-use")).toHaveTextContent("1,500 evaluations in development in the last 7 days. After archiving");
  });
});
