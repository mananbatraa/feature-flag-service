/** Pure helpers for usage reports: colors, wording, chart layout. */
import type { UsageBucket, UsageStatus, Variation, VariationCount } from "../api/types";
import { variationLabel } from "./targeting";

/** One fixed color per variation index, checked for color-vision deficiency
 * in this order. Used wherever a variation is drawn. */
const VARIATION_COLORS = ["#257de0", "#f47230", "#00b894", "#f2a600", "#ee7fac", "#008a17", "#6a4ce2", "#ec4647"];
const DEFAULT_COLOR = "#8a8a94";
const OTHER_COLOR = "#c4c4cd";

export const variationColor = (i: number) => VARIATION_COLORS[i] ?? OTHER_COLOR;

/** A chart series: a variation, the code default, or everything past the
 * palette folded together (a repeated color would name two variations). */
export interface Series {
  id: string;
  label: string;
  color: string;
}

function seriesId(variation: number | null): string {
  if (variation === null) return "default";
  return variation < VARIATION_COLORS.length ? String(variation) : "other";
}

function seriesFor(id: string, variations: Variation[]): Series {
  if (id === "default") return { id, label: "Code default", color: DEFAULT_COLOR };
  if (id === "other") return { id, label: "Other variations", color: OTHER_COLOR };
  const i = Number(id);
  return { id, label: variationLabel(variations[i], i), color: variationColor(i) };
}

/** Sums counts per series. */
export function bySeries(counts: VariationCount[]): Map<string, number> {
  const out = new Map<string, number>();
  for (const c of counts) out.set(seriesId(c.variation), (out.get(seriesId(c.variation)) ?? 0) + c.count);
  return out;
}

const ORDER = [...VARIATION_COLORS.keys()].map(String).concat("other", "default");

/** The series that occur in a report, in a fixed order. */
export function seriesOf(counts: VariationCount[], variations: Variation[]): Series[] {
  const present = bySeries(counts);
  return ORDER.filter((id) => present.has(id)).map((id) => seriesFor(id, variations));
}

export const bucketTotal = (b: UsageBucket) => b.counts.reduce((a, c) => a + c.count, 0);

/** A round axis maximum that covers max and halves to a whole number. */
export function niceMax(max: number): number {
  if (max <= 2) return 2;
  const pow = 10 ** Math.floor(Math.log10(max));
  const step = [1, 2, 4, 6, 8, 10].find((m) => m * pow >= max)!;
  return step * pow;
}

const compact = new Intl.NumberFormat("en-US", { notation: "compact", maximumFractionDigits: 1 });
const full = new Intl.NumberFormat("en-US");
export const formatCount = (n: number) => (n < 10_000 ? full.format(n) : compact.format(n));

export const windowLabel = (days: number) => (days === 1 ? "last 24 hours" : `last ${days} days`);

/** Label for a bucket. Days are UTC days, so they are named in UTC; hours are
 * shown in the reader's time zone. */
export function bucketLabel(start: string, interval: "hour" | "day"): string {
  const d = new Date(start);
  return interval === "day"
    ? d.toLocaleDateString("en-US", { month: "short", day: "numeric", timeZone: "UTC" })
    : d.toLocaleTimeString("en-US", { hour: "numeric", minute: "2-digit" });
}

export const isRemovalCandidate = (s: UsageStatus | undefined) => s === "launched" || s === "inactive";

export const STATUS_LABEL: Record<UsageStatus, string> = {
  active: "In use",
  launched: "Fully launched",
  inactive: "Not evaluated",
  new: "New",
  unknown: "No data yet",
};

/** What a status means and what to do about it. */
export function explainStatus(status: UsageStatus, days: number, served: string): string {
  switch (status) {
    case "launched":
      return `Everyone got "${served}" for the ${windowLabel(days)}, and the targeting allows nothing else. Replace the check with that value in your code, then archive the flag.`;
    case "inactive":
      return `No SDK evaluated this flag here in the ${windowLabel(days)}. If the code that used it is gone, archive it.`;
    case "new":
      return "Not evaluated yet. This flag was created recently.";
    case "unknown":
      return `Not evaluated as far as we know, but SDKs in this environment have not been reporting for the whole ${windowLabel(days)}.`;
    default:
      return "";
  }
}
