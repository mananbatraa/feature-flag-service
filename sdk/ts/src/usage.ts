import type { EvalResult, Ruleset } from "./types.js";

/** The page this runs in, if any. Typed by hand so that Node projects without
 * the DOM library can compile this file. */
interface Page {
  readonly visibilityState: string;
  addEventListener(type: "visibilitychange", fn: () => void): void;
  removeEventListener(type: "visibilitychange", fn: () => void): void;
}
const currentPage = () => (globalThis as { document?: Page }).document;

/** Limits the server puts on one report. */
const MAX_COUNTS = 2000;
const MAX_COUNT = 1_000_000_000;

export interface UsageCount {
  flag: string;
  /** null: the caller got its default value. */
  variation: number | null;
  count: number;
}

/** What happened to a report: "retry" keeps the counts for the next one,
 * "drop" gives up on them, "stop" means the server takes no reports. */
export type ReportOutcome = "ok" | "retry" | "drop" | "stop";

export interface UsageReporterOptions {
  intervalMs: number;
  /** Sends one report. lastChance: the page may be going away. */
  send: (counts: UsageCount[], lastChance: boolean) => Promise<ReportOutcome>;
}

/**
 * Counts which flags were evaluated and what they served, and reports the
 * totals periodically (and when a page is hidden, since it may never come
 * back). Only counts leave the process, never evaluation contexts.
 */
export class UsageReporter {
  private counts = new Map<string, UsageCount>();
  private timer: ReturnType<typeof setTimeout> | undefined;
  private stopped = false;
  private flushing: Promise<void> | null = null;
  private readonly page = currentPage();

  constructor(private readonly opts: UsageReporterOptions) {}

  start(): void {
    this.schedule();
    this.page?.addEventListener("visibilitychange", this.onVisibility);
  }

  /** Counts one evaluation. Flags missing from the ruleset are ignored, so
   * memory is bounded by the flags that exist. */
  record(rs: Ruleset | null, flag: string, r: EvalResult, usedDefault: boolean): void {
    if (this.stopped || !rs) return;
    const variation = usedDefault ? null : r.variation;
    if (variation === null && !Object.hasOwn(rs.flags, flag)) return;
    this.add({ flag, variation, count: 1 });
  }

  /** Reports everything counted so far. */
  flush(lastChance = false): Promise<void> {
    // One at a time: two overlapping flushes could finish out of order and
    // "stop" or "retry" handling would race.
    this.flushing = (this.flushing ?? Promise.resolve()).then(() => this.drain(lastChance));
    return this.flushing;
  }

  /** Stops reporting after one last report. */
  async close(): Promise<void> {
    this.halt();
    await this.flush(true);
  }

  private halt() {
    clearTimeout(this.timer);
    this.timer = undefined;
    this.page?.removeEventListener("visibilitychange", this.onVisibility);
  }

  private add(c: UsageCount) {
    const key = `${c.variation}:${c.flag}`;
    const cur = this.counts.get(key);
    if (cur) cur.count += c.count;
    else this.counts.set(key, { ...c });
  }

  /** Removes and returns up to one report's worth of counts. */
  private take(): UsageCount[] {
    const out: UsageCount[] = [];
    for (const [key, c] of this.counts) {
      if (out.length === MAX_COUNTS) break;
      this.counts.delete(key);
      out.push({ ...c, count: Math.min(c.count, MAX_COUNT) });
    }
    return out;
  }

  private async drain(lastChance: boolean): Promise<void> {
    while (this.counts.size > 0 && !this.stopped) {
      const batch = this.take();
      const outcome = await this.opts.send(batch, lastChance).catch((): ReportOutcome => "retry");
      if (outcome === "stop") {
        this.stopped = true;
        this.counts.clear();
        this.halt();
      } else if (outcome === "retry") {
        for (const c of batch) this.add(c);
        return;
      }
    }
  }

  private schedule() {
    // Jitter, so many clients started together do not report together.
    const wait = this.opts.intervalMs * (0.5 + Math.random());
    this.timer = setTimeout(() => {
      void this.flush().then(() => {
        if (this.timer !== undefined) this.schedule();
      });
    }, wait);
    // Never keep a Node process alive just to report usage.
    (this.timer as { unref?: () => void }).unref?.();
  }

  private readonly onVisibility = () => {
    if (this.page?.visibilityState === "hidden") void this.flush(true);
  };
}
