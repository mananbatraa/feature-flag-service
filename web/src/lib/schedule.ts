import type { ScheduledChange, Variation } from "../api/types";
import { describeServe } from "./targeting";

const two = (n: number) => String(n).padStart(2, "0");

/** Formats a time for <input type="datetime-local">, in the browser's time zone. */
export function toLocalInput(d: Date): string {
  return `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())}T${two(d.getHours())}:${two(d.getMinutes())}`;
}

/** The next full hour that is at least 30 minutes away. */
export function defaultRunAt(now = new Date()): Date {
  const d = new Date(now.getTime() + 90 * 60_000);
  d.setMinutes(0, 0, 0);
  return d;
}

/** Says what a scheduled change does, e.g. "Turn on, default rule: 10% On / 90% Off". */
export function describeChange(c: Pick<ScheduledChange, "enabled" | "fallthrough">, variations: Variation[]): string {
  const parts: string[] = [];
  if (c.enabled !== undefined) parts.push(c.enabled ? "Turn on" : "Turn off");
  if (c.fallthrough) parts.push(`${parts.length ? "default" : "Default"} rule: ${describeServe(c.fallthrough, variations)}`);
  return parts.join(", ");
}

/** "in 5m", "in 3h", "in 2d"; "now" once the time has come. */
export function timeUntil(iso: string, now = Date.now()): string {
  const s = Math.round((new Date(iso).getTime() - now) / 1000);
  if (s <= 0) return "now";
  if (s < 60) return "in under a minute";
  if (s < 3600) return `in ${Math.floor(s / 60)}m`;
  if (s < 86400) return `in ${Math.floor(s / 3600)}h`;
  return `in ${Math.floor(s / 86400)}d`;
}
