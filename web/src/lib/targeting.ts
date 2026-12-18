/**
 * Conversion between the API's targeting JSON and the editor's form state
 * (strings for inputs, percentages instead of weights). Pure functions so
 * they are unit-tested without rendering.
 */
import type { ConfigInput } from "../api/client";
import { TOTAL_WEIGHT, type Clause, type EnvConfig, type JSONValue, type Op, type Serve, type SegmentRule, type Variation } from "../api/types";

export type ValueType = "text" | "number" | "boolean";

export interface ClauseForm {
  attribute: string;
  op: Op;
  values: string;
  valueType: ValueType;
  negate: boolean;
}

export interface ServeForm {
  mode: "variation" | "rollout";
  variation: number;
  percents: string[];
  bucketBy: string;
}

export interface RuleForm {
  id: string;
  description: string;
  clauses: ClauseForm[];
  serve: ServeForm;
}

export interface TargetingForm {
  enabled: boolean;
  offVariation: number;
  targets: string[]; // per variation: comma-separated context keys
  rules: RuleForm[];
  fallthrough: ServeForm;
  prerequisites: { key: string; variation: number }[];
}

export const OPS: { op: Op; label: string; numeric?: boolean }[] = [
  { op: "in", label: "is one of" },
  { op: "startsWith", label: "starts with" },
  { op: "endsWith", label: "ends with" },
  { op: "contains", label: "contains" },
  { op: "matches", label: "matches regex" },
  { op: "lessThan", label: "<", numeric: true },
  { op: "lessThanOrEqual", label: "≤", numeric: true },
  { op: "greaterThan", label: ">", numeric: true },
  { op: "greaterThanOrEqual", label: "≥", numeric: true },
  { op: "before", label: "before (date)" },
  { op: "after", label: "after (date)" },
  { op: "semVerEqual", label: "version =" },
  { op: "semVerLessThan", label: "version <" },
  { op: "semVerGreaterThan", label: "version >" },
  { op: "segmentMatch", label: "is in segment" },
];

const NUMERIC = new Set<Op>(OPS.filter((o) => o.numeric).map((o) => o.op));

export const weightToPercent = (w: number) => String(Math.round(w) / 1000);
export const percentToWeight = (p: string) => Math.round(Number.parseFloat(p) * 1000);

export function newRuleId(): string {
  return "rule-" + Math.random().toString(36).slice(2, 8);
}

export function emptyClause(): ClauseForm {
  return { attribute: "", op: "in", values: "", valueType: "text", negate: false };
}

export function serveToForm(s: Serve | undefined, n: number): ServeForm {
  if (s?.rollout) {
    const percents = Array.from({ length: n }, () => "0");
    for (const wv of s.rollout.variations) if (wv.variation < n) percents[wv.variation] = weightToPercent(wv.weight);
    return { mode: "rollout", variation: 0, percents, bucketBy: s.rollout.bucketBy ?? "" };
  }
  const even = Array.from({ length: n }, (_, i) => weightToPercent(i === 0 ? TOTAL_WEIGHT - Math.floor(TOTAL_WEIGHT / n) * (n - 1) : Math.floor(TOTAL_WEIGHT / n)));
  return { mode: "variation", variation: s?.variation ?? 0, percents: even, bucketBy: "" };
}

function valueToText(v: JSONValue): string {
  return typeof v === "string" ? v : JSON.stringify(v);
}

export function clauseToForm(c: Clause): ClauseForm {
  const vs = c.values ?? [];
  const valueType: ValueType = vs.length > 0 && vs.every((v) => typeof v === "number") ? "number" : vs.length > 0 && vs.every((v) => typeof v === "boolean") ? "boolean" : "text";
  return { attribute: c.attribute ?? "", op: c.op, values: vs.map(valueToText).join(", "), valueType, negate: c.negate ?? false };
}

export function toForm(c: EnvConfig, variations: Variation[]): TargetingForm {
  const n = variations.length;
  const targets = Array.from({ length: n }, () => "");
  for (const t of c.targets ?? []) if (t.variation < n) targets[t.variation] = t.values.join(", ");
  return {
    enabled: c.enabled,
    offVariation: c.offVariation,
    targets,
    rules: (c.rules ?? []).map((r) => ({ id: r.id, description: r.description ?? "", clauses: r.clauses.map(clauseToForm), serve: serveToForm(r.serve, n) })),
    fallthrough: serveToForm(c.fallthrough, n),
    prerequisites: (c.prerequisites ?? []).map((p) => ({ ...p })),
  };
}

export const splitList = (s: string) =>
  s
    .split(/[,\n]/)
    .map((x) => x.trim())
    .filter((x) => x !== "");

/** Problems found before sending, keyed like the server's field paths. */
export class FormError extends Error {
  constructor(readonly problems: { field: string; message: string }[]) {
    super(problems.map((p) => `${p.field}: ${p.message}`).join("; "));
  }
}

export function clauseFromForm(c: ClauseForm, field: string, problems: { field: string; message: string }[]): Clause {
  const raw = splitList(c.values);
  let values: JSONValue[] = raw;
  if (NUMERIC.has(c.op) || (c.op === "in" && c.valueType === "number")) {
    values = raw.map((v) => {
      const n = Number(v);
      if (v === "" || Number.isNaN(n)) problems.push({ field: `${field}.values`, message: `"${v}" is not a number` });
      return n;
    });
  } else if (c.op === "in" && c.valueType === "boolean") {
    values = raw.map((v) => {
      if (v !== "true" && v !== "false") problems.push({ field: `${field}.values`, message: `"${v}" is not true or false` });
      return v === "true";
    });
  } else if (c.op === "after" || c.op === "before") {
    values = raw.map((v) => (/^-?\d+$/.test(v) ? Number(v) : v));
  }
  if (raw.length === 0) problems.push({ field: `${field}.values`, message: "enter at least one value" });
  if (c.op !== "segmentMatch" && c.attribute.trim() === "") problems.push({ field: `${field}.attribute`, message: "enter an attribute" });
  const out: Clause = { op: c.op, values };
  if (c.op !== "segmentMatch") out.attribute = c.attribute.trim();
  if (c.negate) out.negate = true;
  return out;
}

export function serveFromForm(s: ServeForm, field: string, problems: { field: string; message: string }[]): Serve {
  if (s.mode === "variation") return { variation: s.variation };
  const variations = s.percents.map((p, i) => ({ variation: i, weight: p.trim() === "" ? 0 : percentToWeight(p) }));
  if (variations.some((v) => Number.isNaN(v.weight) || v.weight < 0)) {
    problems.push({ field: `${field}.rollout`, message: "percentages must be numbers ≥ 0" });
  } else {
    const sum = variations.reduce((a, v) => a + v.weight, 0);
    if (sum !== TOTAL_WEIGHT) problems.push({ field: `${field}.rollout`, message: `percentages add up to ${sum / 1000}%, not 100%` });
  }
  const rollout: NonNullable<Serve["rollout"]> = { variations: variations.filter((v) => v.weight > 0) };
  if (rollout.variations.length === 0) rollout.variations = variations;
  if (s.bucketBy.trim() !== "") rollout.bucketBy = s.bucketBy.trim();
  return { rollout };
}

/** Builds the PUT body, or throws FormError. */
export function fromForm(f: TargetingForm, version: number, comment: string): ConfigInput {
  const problems: { field: string; message: string }[] = [];
  const seen = new Map<string, number>();
  const targets = f.targets
    .map((t, variation) => ({ variation, values: splitList(t) }))
    .filter((t) => t.values.length > 0);
  for (const t of targets) {
    for (const v of t.values) {
      if (seen.has(v)) problems.push({ field: `targets[${t.variation}]`, message: `"${v}" is targeted twice` });
      seen.set(v, t.variation);
    }
  }
  const rules = f.rules.map((r, i) => {
    if (r.clauses.length === 0) problems.push({ field: `rules[${i}].clauses`, message: "add at least one condition" });
    return {
      id: r.id,
      ...(r.description.trim() ? { description: r.description.trim() } : {}),
      clauses: r.clauses.map((c, j) => clauseFromForm(c, `rules[${i}].clauses[${j}]`, problems)),
      serve: serveFromForm(r.serve, `rules[${i}].serve`, problems),
    };
  });
  const fallthrough = serveFromForm(f.fallthrough, "fallthrough", problems);
  const prerequisites = f.prerequisites.filter((p) => p.key !== "");
  if (problems.length > 0) throw new FormError(problems);
  return { enabled: f.enabled, offVariation: f.offVariation, fallthrough, targets, rules, prerequisites, version, comment };
}

export function segmentRulesFromForm(
  rules: { id: string; clauses: ClauseForm[]; percent: string; bucketBy: string }[],
): SegmentRule[] {
  const problems: { field: string; message: string }[] = [];
  const out = rules.map((r, i) => {
    if (r.clauses.length === 0) problems.push({ field: `rules[${i}].clauses`, message: "add at least one condition" });
    const rule: SegmentRule = { id: r.id, clauses: r.clauses.map((c, j) => clauseFromForm(c, `rules[${i}].clauses[${j}]`, problems)) };
    if (r.clauses.some((c) => c.op === "segmentMatch")) problems.push({ field: `rules[${i}]`, message: "segments cannot use other segments" });
    if (r.percent.trim() !== "") {
      const w = percentToWeight(r.percent);
      if (Number.isNaN(w) || w < 0 || w > TOTAL_WEIGHT) problems.push({ field: `rules[${i}].weight`, message: "percentage must be between 0 and 100" });
      rule.weight = w;
    }
    if (r.bucketBy.trim() !== "") rule.bucketBy = r.bucketBy.trim();
    return rule;
  });
  if (problems.length > 0) throw new FormError(problems);
  return out;
}

/** Human label for a variation: its name, else its value. */
export function variationLabel(v: Variation | undefined, i: number): string {
  if (!v) return `#${i}`;
  if (v.name) return v.name;
  return typeof v.value === "string" ? v.value : JSON.stringify(v.value);
}

/** One-line summary of what a serve does, for the flag list. */
export function describeServe(s: Serve, variations: Variation[]): string {
  if (s.rollout) {
    return s.rollout.variations
      .filter((v) => v.weight > 0)
      .map((v) => `${weightToPercent(v.weight)}% ${variationLabel(variations[v.variation], v.variation)}`)
      .join(" / ");
  }
  return variationLabel(variations[s.variation ?? 0], s.variation ?? 0);
}

/** Turns a display name into a resource key (lowercase, [a-z0-9._-]). */
export const slug = (s: string) =>
  s
    .toLowerCase()
    .replace(/[^a-z0-9._-]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 100);

export type FlagSortKey = "name" | "key" | "updated" | "status";
export interface FlagSort {
  by: FlagSortKey;
  dir: "asc" | "desc";
}

/** Orders flags for the list view. "updated" and "status" look at the given
 * environment; ties fall back to the flag key so the order is stable. */
export function sortFlags<T extends { key: string; name: string; updatedAt: string; environments: Record<string, { enabled: boolean; updatedAt: string } | undefined> }>(
  flags: readonly T[],
  sort: FlagSort,
  env: string,
): T[] {
  const updated = (f: T) => Date.parse(f.environments[env]?.updatedAt ?? f.updatedAt) || 0;
  const cmp = (a: T, b: T): number => {
    switch (sort.by) {
      case "name":
        return a.name.localeCompare(b.name, undefined, { sensitivity: "base", numeric: true });
      case "key":
        return 0;
      case "updated":
        return updated(a) - updated(b);
      case "status":
        return Number(a.environments[env]?.enabled ?? false) - Number(b.environments[env]?.enabled ?? false);
    }
  };
  const sign = sort.dir === "asc" ? 1 : -1;
  return [...flags].sort((a, b) => sign * (cmp(a, b) || a.key.localeCompare(b.key)));
}

/** Copies a rule for the "Duplicate" button: new id, deep-copied clauses. */
export function duplicateRule(r: RuleForm): RuleForm {
  return {
    ...r,
    id: newRuleId(),
    description: r.description ? `${r.description} (copy)` : "",
    clauses: r.clauses.map((c) => ({ ...c })),
    serve: { ...r.serve, percents: [...r.serve.percents] },
  };
}
