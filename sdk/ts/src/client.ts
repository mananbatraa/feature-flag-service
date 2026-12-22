import { evaluate, evaluateAll } from "./evaluate.js";
import { readSSE } from "./sse.js";
import type { EvalContext, EvalResult, Flag, JSONValue, Ruleset, Segment } from "./types.js";
import { UsageReporter, type ReportOutcome, type UsageCount } from "./usage.js";

export interface Logger {
  warn(msg: string, ...args: unknown[]): void;
  error(msg: string, ...args: unknown[]): void;
}

/** Persists the last ruleset so the next start can evaluate immediately
 * (for example `localStorage` in a browser). */
export interface RulesetCache {
  get(): string | null | Promise<string | null>;
  set(value: string): void | Promise<void>;
}

export interface ClientOptions {
  baseUrl: string;
  sdkKey: string;
  fetch?: typeof fetch;
  logger?: Logger;
  initialBackoffMs?: number;
  maxBackoffMs?: number;
  /** Reconnect when the stream is silent this long (server heartbeat: 15s). */
  readTimeoutMs?: number;
  /** Start from this ruleset before the server answers. */
  bootstrap?: Ruleset;
  cache?: RulesetCache;
  /** How often to report which flags were evaluated and what they served
   * (default: one minute, jittered). Only counts are sent, never contexts;
   * the dashboard uses them to find flags that can be removed. */
  usageIntervalMs?: number;
  /** Turns usage reports off. */
  disableUsage?: boolean;
}

export interface ChangeEvent {
  kind: "put" | "flag" | "segment";
  key?: string;
  version: number;
}

export class UnauthorizedError extends Error {
  constructor() {
    super("feature flags: SDK key rejected");
    this.name = "UnauthorizedError";
  }
}

/** The server answered 429; the client waits at least retryAfterMs. */
export class RateLimitedError extends Error {
  constructor(readonly retryAfterMs: number) {
    super(`feature flags: rate limited by the server; retry after ${retryAfterMs}ms`);
    this.name = "RateLimitedError";
  }
}

interface PatchMessage {
  kind: "flag" | "segment";
  key: string;
  version: number;
  data?: Flag | Segment;
}

const sleep = (ms: number, signal: AbortSignal) =>
  new Promise<void>((resolve) => {
    if (signal.aborted) return resolve();
    const t = setTimeout(resolve, ms);
    signal.addEventListener("abort", () => {
      clearTimeout(t);
      resolve();
    }, { once: true });
  });

/**
 * Keeps a live copy of one environment's ruleset and evaluates flags
 * locally. Evaluation methods never throw and never wait on the network:
 * before the first ruleset arrives they return the caller's default.
 */
export class FlagClient {
  private ruleset: Ruleset | null = null;
  private readonly listeners = new Set<(ev: ChangeEvent) => void>();
  private readonly stop = new AbortController();
  private readyResolve!: () => void;
  private readonly readyPromise: Promise<void>;
  private lastError: Error | null = null;
  private readonly opts: Required<Omit<ClientOptions, "bootstrap" | "cache" | "fetch" | "logger" | "disableUsage">> & ClientOptions;
  private readonly doFetch: typeof fetch;
  private readonly log: Logger;
  private loop: Promise<void> | null = null;
  private usage: UsageReporter | null = null;

  constructor(options: ClientOptions) {
    this.opts = {
      initialBackoffMs: 500,
      maxBackoffMs: 30_000,
      readTimeoutMs: 45_000,
      usageIntervalMs: 60_000,
      ...options,
      baseUrl: options.baseUrl.replace(/\/+$/, ""),
    };
    this.doFetch = options.fetch ?? globalThis.fetch.bind(globalThis);
    this.log = options.logger ?? console;
    this.readyPromise = new Promise((resolve) => (this.readyResolve = resolve));
    if (options.bootstrap) this.applyPut(options.bootstrap, false);
  }

  /** Starts streaming; called by createClient. */
  start(): this {
    if (!this.loop) {
      if (!this.opts.disableUsage) {
        this.usage = new UsageReporter({ intervalMs: this.opts.usageIntervalMs, send: (counts, last) => this.sendUsage(counts, last) });
        this.usage.start();
      }
      this.loop = this.run();
    }
    return this;
  }

  /** Resolves once a ruleset is available; rejects if the key is rejected or
   * the timeout passes first. */
  async waitForInitialization(timeoutMs?: number): Promise<void> {
    if (timeoutMs === undefined) {
      await this.readyPromise;
    } else {
      let timer: ReturnType<typeof setTimeout> | undefined;
      const timeout = new Promise<never>((_, reject) => {
        timer = setTimeout(() => reject(new Error(`feature flags: not initialized after ${timeoutMs}ms${this.lastError ? ` (${this.lastError.message})` : ""}`)), timeoutMs);
      });
      try {
        await Promise.race([this.readyPromise, timeout]);
      } finally {
        clearTimeout(timer);
      }
    }
    if (!this.ruleset) throw this.lastError ?? new Error("feature flags: not initialized");
  }

  get initialized(): boolean {
    return this.ruleset !== null;
  }

  get error(): Error | null {
    return this.lastError;
  }

  /** The current ruleset snapshot (treat as read-only). */
  get snapshot(): Ruleset | null {
    return this.ruleset;
  }

  /** Subscribes to updates; returns an unsubscribe function. */
  onChange(fn: (ev: ChangeEvent) => void): () => void {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  }

  variationDetail(key: string, ctx: EvalContext): EvalResult {
    const rs = this.ruleset;
    const r = evaluate(rs, key, ctx);
    this.usage?.record(rs, key, r, false);
    return r;
  }

  private typed<T>(key: string, ctx: EvalContext, def: T, check: (v: unknown) => boolean): T {
    const rs = this.ruleset;
    const r = evaluate(rs, key, ctx);
    const ok = r.variation !== null && check(r.value);
    this.usage?.record(rs, key, r, !ok);
    return ok ? (r.value as T) : def;
  }

  boolVariation(key: string, ctx: EvalContext, def: boolean): boolean {
    return this.typed(key, ctx, def, (v) => typeof v === "boolean");
  }

  stringVariation(key: string, ctx: EvalContext, def: string): string {
    return this.typed(key, ctx, def, (v) => typeof v === "string");
  }

  numberVariation(key: string, ctx: EvalContext, def: number): number {
    return this.typed(key, ctx, def, (v) => typeof v === "number");
  }

  jsonVariation<T extends JSONValue = JSONValue>(key: string, ctx: EvalContext, def: T): T {
    return this.typed(key, ctx, def, () => true);
  }

  /** Evaluates every flag (e.g. to bootstrap a page). Not counted as usage:
   * it does not show which flags the code needs. */
  allFlags(ctx: EvalContext): Record<string, JSONValue> {
    const out: Record<string, JSONValue> = {};
    if (!this.ruleset) return out;
    for (const [k, r] of Object.entries(evaluateAll(this.ruleset, ctx))) {
      if (r.variation !== null) out[k] = r.value;
    }
    return out;
  }

  /** Stops streaming and sends a last usage report, waiting at most two
   * seconds for it. */
  async close(): Promise<void> {
    this.stop.abort();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const giveUp = new Promise<void>((resolve) => (timer = setTimeout(resolve, 2000)));
    await Promise.race([this.usage?.close(), giveUp]);
    clearTimeout(timer);
    await this.loop;
  }

  /** Not tied to close(): aborting a report the server has already counted
   * would lead to counting it twice. */
  private async sendUsage(counts: UsageCount[], keepalive: boolean): Promise<ReportOutcome> {
    const ac = new AbortController();
    const timer = setTimeout(() => ac.abort(), 10_000);
    try {
      const res = await this.doFetch(this.opts.baseUrl + "/sdk/v1/usage", {
        method: "POST",
        headers: { Authorization: `Bearer ${this.opts.sdkKey}`, "Content-Type": "application/json" },
        body: JSON.stringify({ counts }),
        keepalive, // lets the request outlive the page
        signal: ac.signal,
      });
      await res.body?.cancel();
      if (res.ok) return "ok";
      if ([401, 403, 404, 405].includes(res.status)) return "stop";
      return res.status === 429 || res.status >= 500 ? "retry" : "drop";
    } finally {
      clearTimeout(timer);
    }
  }

  private emit(ev: ChangeEvent) {
    for (const fn of this.listeners) {
      try {
        fn(ev);
      } catch (err) {
        this.log.error("feature flags: change listener threw", err);
      }
    }
  }

  private persist() {
    const cache = this.opts.cache;
    if (!cache || !this.ruleset) return;
    const raw = JSON.stringify(this.ruleset);
    Promise.resolve()
      .then(() => cache.set(raw))
      .catch((err) => this.log.warn("feature flags: cache write failed", err));
  }

  private applyPut(rs: Ruleset, persist: boolean) {
    this.ruleset = { ...rs, flags: rs.flags ?? {}, segments: rs.segments ?? {} };
    this.readyResolve();
    if (persist) this.persist();
    this.emit({ kind: "put", version: rs.version });
  }

  /** Applies a patch or delete if it is newer than what we have. */
  private applyPatch(name: "patch" | "delete", m: PatchMessage) {
    const cur = this.ruleset;
    if (!cur) return;
    const coll = m.kind === "flag" ? cur.flags : m.kind === "segment" ? cur.segments : null;
    if (!coll) return;
    const existing = coll[m.key];
    if (existing && existing.version >= m.version) return;
    const nextColl: Record<string, Flag | Segment> = Object.fromEntries(Object.entries(coll).filter(([k]) => k !== m.key));
    if (name === "patch" && m.data) nextColl[m.key] = m.data;
    this.ruleset = {
      ...cur,
      version: Math.max(cur.version, m.version),
      flags: m.kind === "flag" ? (nextColl as Record<string, Flag>) : cur.flags,
      segments: m.kind === "segment" ? (nextColl as Record<string, Segment>) : cur.segments,
    };
    this.persist();
    this.emit({ kind: m.kind, key: m.key, version: m.version });
  }

  private async request(path: string, signal: AbortSignal): Promise<Response> {
    const res = await this.doFetch(this.opts.baseUrl + path, {
      headers: { Authorization: `Bearer ${this.opts.sdkKey}`, Accept: path.endsWith("/stream") ? "text/event-stream" : "application/json" },
      signal,
    });
    if (res.status === 401 || res.status === 403) {
      await res.body?.cancel();
      throw new UnauthorizedError();
    }
    if (res.status === 429) {
      await res.body?.cancel();
      const secs = Number.parseInt(res.headers.get("Retry-After") ?? "", 10);
      throw new RateLimitedError(Math.max(Number.isFinite(secs) ? secs : 1, 1) * 1000);
    }
    if (!res.ok || !res.body) {
      const text = await res.text().catch(() => "");
      throw new Error(`feature flags: ${path} returned ${res.status}: ${text.slice(0, 200)}`);
    }
    return res;
  }

  private async loadCache() {
    if (this.ruleset || !this.opts.cache) return;
    try {
      const raw = await this.opts.cache.get();
      if (raw && !this.ruleset) this.applyPut(JSON.parse(raw) as Ruleset, false);
    } catch (err) {
      this.log.warn("feature flags: ignoring unreadable cache", err);
    }
  }

  private async run(): Promise<void> {
    await this.loadCache();
    let backoff = this.opts.initialBackoffMs;
    while (!this.stop.signal.aborted) {
      const started = Date.now();
      try {
        await this.streamOnce();
        this.lastError = new Error("feature flags: stream ended");
      } catch (err) {
        if (this.stop.signal.aborted) return;
        if (err instanceof UnauthorizedError) {
          this.lastError = err;
          this.log.error(err.message + "; not retrying");
          this.readyResolve();
          return;
        }
        this.lastError = err instanceof Error ? err : new Error(String(err));
      }
      if (this.stop.signal.aborted) return;
      if (Date.now() - started > 60_000) backoff = this.opts.initialBackoffMs;
      if (!this.ruleset) {
        try {
          await this.fetchOnce();
        } catch (err) {
          if (err instanceof UnauthorizedError) {
            this.lastError = err;
            this.readyResolve();
            return;
          }
        }
      }
      let delay = backoff / 2 + Math.random() * (backoff / 2);
      if (this.lastError instanceof RateLimitedError) delay = Math.max(delay, this.lastError.retryAfterMs);
      this.log.warn(`feature flags: stream disconnected (${this.lastError?.message}); reconnecting in ${Math.round(delay)}ms`);
      await sleep(delay, this.stop.signal);
      backoff = Math.min(backoff * 2, this.opts.maxBackoffMs);
    }
  }

  private async fetchOnce(): Promise<void> {
    const res = await this.request("/sdk/v1/ruleset", this.stop.signal);
    this.applyPut((await res.json()) as Ruleset, true);
  }

  private async streamOnce(): Promise<void> {
    const ac = new AbortController();
    const onStop = () => ac.abort();
    this.stop.signal.addEventListener("abort", onStop, { once: true });
    let idle: ReturnType<typeof setTimeout> | undefined;
    const kick = () => {
      clearTimeout(idle);
      idle = setTimeout(() => ac.abort(new Error("stream idle")), this.opts.readTimeoutMs);
    };
    try {
      kick();
      const res = await this.request("/sdk/v1/stream", ac.signal);
      for await (const msg of readSSE(res.body!)) {
        kick();
        if (msg.event === "put") {
          this.applyPut(JSON.parse(msg.data) as Ruleset, true);
          this.lastError = null;
        } else if (msg.event === "patch" || msg.event === "delete") {
          this.applyPatch(msg.event, JSON.parse(msg.data) as PatchMessage);
        }
      }
    } finally {
      clearTimeout(idle);
      this.stop.signal.removeEventListener("abort", onStop);
      ac.abort();
    }
  }
}

/** Creates a client and starts streaming. */
export function createClient(options: ClientOptions): FlagClient {
  return new FlagClient(options).start();
}
