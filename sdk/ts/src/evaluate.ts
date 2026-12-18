/**
 * Flag evaluation, a line-by-line port of eval/evaluate.go and
 * eval/operators.go. Both implementations are checked against
 * testdata/eval-vectors.json and testdata/bucket-vectors.json.
 */
import { murmur3 } from "./murmur3.js";
import { compareSemver, parseSemver } from "./semver.js";
import {
  TOTAL_WEIGHT,
  type Clause,
  type ErrorKind,
  type EvalContext,
  type EvalResult,
  type Flag,
  type Op,
  type Reason,
  type Ruleset,
  type Segment,
  type Serve,
} from "./types.js";

const MAX_PREREQUISITE_DEPTH = 16;

const RFC3339 = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$/;

function getAttr(ctx: EvalContext, attr: string): { ok: boolean; value: unknown } {
  if (attr === "key") return { ok: ctx.key !== "", value: ctx.key };
  const attrs = ctx.attributes;
  if (!attrs || !Object.prototype.hasOwnProperty.call(attrs, attr)) return { ok: false, value: undefined };
  const v = attrs[attr];
  if (v === null || v === undefined) return { ok: false, value: undefined };
  return { ok: true, value: v };
}

function bucketValue(v: unknown): string | null {
  if (typeof v === "string") return v;
  if (typeof v === "number" && Number.isInteger(v) && Math.abs(v) < 2 ** 53) {
    return String(Math.trunc(v) || 0); // || 0 turns -0 into 0, as Go's int64 conversion does
  }
  return null;
}

/**
 * The context's bucket in [0, 100000) for a flag or segment key and salt.
 * Contexts whose bucket-by attribute is missing or not a string/integer get
 * bucket 0 and ok false.
 */
export function bucket(ctx: EvalContext, key: string, salt: string, bucketBy = ""): { bucket: number; ok: boolean } {
  const { ok, value } = getAttr(ctx, bucketBy || "key");
  if (!ok) return { bucket: 0, ok: false };
  const s = bucketValue(value);
  if (s === null) return { bucket: 0, ok: false };
  return { bucket: murmur3(`${key}.${salt}.${s}`) % TOTAL_WEIGHT, ok: true };
}

const regexCache = new Map<string, RegExp | null>();

function compileCached(pattern: string): RegExp | null {
  if (regexCache.has(pattern)) return regexCache.get(pattern) ?? null;
  let re: RegExp | null;
  try {
    re = new RegExp(pattern);
  } catch {
    re = null;
  }
  if (regexCache.size > 1000) regexCache.clear();
  regexCache.set(pattern, re);
  return re;
}

function toMillis(v: unknown): number | null {
  if (typeof v === "number") return Number.isFinite(v) ? Math.trunc(v) : null;
  if (typeof v !== "string" || !RFC3339.test(v)) return null;
  const t = Date.parse(v);
  return Number.isNaN(t) ? null : t;
}

function equal(a: unknown, b: unknown): boolean {
  if (typeof a === "number") return typeof b === "number" && a === b;
  if (typeof a === "string" || typeof a === "boolean") return typeof b === typeof a && a === b;
  return false;
}

function matchOne(op: Op, attr: unknown, want: unknown): boolean {
  switch (op) {
    case "in":
      return equal(attr, want);
    case "startsWith":
    case "endsWith":
    case "contains":
    case "matches": {
      if (typeof attr !== "string" || typeof want !== "string") return false;
      if (op === "startsWith") return attr.startsWith(want);
      if (op === "endsWith") return attr.endsWith(want);
      if (op === "contains") return attr.includes(want);
      const re = compileCached(want);
      return re !== null && re.test(attr);
    }
    case "lessThan":
    case "lessThanOrEqual":
    case "greaterThan":
    case "greaterThanOrEqual": {
      if (typeof attr !== "number" || typeof want !== "number") return false;
      if (op === "lessThan") return attr < want;
      if (op === "lessThanOrEqual") return attr <= want;
      if (op === "greaterThan") return attr > want;
      return attr >= want;
    }
    case "before":
    case "after": {
      const a = toMillis(attr);
      const w = toMillis(want);
      if (a === null || w === null) return false;
      return op === "before" ? a < w : a > w;
    }
    case "semVerEqual":
    case "semVerLessThan":
    case "semVerGreaterThan": {
      if (typeof attr !== "string" || typeof want !== "string") return false;
      const a = parseSemver(attr);
      const w = parseSemver(want);
      if (!a || !w) return false;
      const c = compareSemver(a, w);
      if (op === "semVerEqual") return c === 0;
      if (op === "semVerLessThan") return c < 0;
      return c > 0;
    }
    default:
      return false;
  }
}

function errorResult(errorKind: ErrorKind): EvalResult {
  return { value: null, variation: null, reason: { kind: "ERROR", errorKind } };
}

class Evaluator {
  constructor(private readonly rs: Ruleset) {}

  variation(f: Flag, idx: number, reason: Reason): EvalResult {
    if (!Number.isInteger(idx) || idx < 0 || idx >= f.variations.length) return errorResult("MALFORMED_FLAG");
    return { value: f.variations[idx]!.value, variation: idx, reason };
  }

  flag(f: Flag, ctx: EvalContext, depth: number, chain: string[]): EvalResult {
    if (!f.enabled) return this.variation(f, f.offVariation, { kind: "OFF" });
    const prereqs = f.prerequisites ?? [];
    if (prereqs.length > 0) {
      if (depth >= MAX_PREREQUISITE_DEPTH || chain.includes(f.key)) return errorResult("MALFORMED_FLAG");
      const nextChain = [...chain, f.key];
      for (const p of prereqs) {
        const pf = this.rs.flags[p.key];
        if (!pf || pf.archived) {
          return this.variation(f, f.offVariation, { kind: "PREREQUISITE_FAILED", prerequisiteKey: p.key });
        }
        const pr = this.flag(pf, ctx, depth + 1, nextChain);
        if (pr.reason.kind === "ERROR" && pr.reason.errorKind === "MALFORMED_FLAG") return errorResult("MALFORMED_FLAG");
        if (!pf.enabled || pr.variation === null || pr.variation !== p.variation) {
          return this.variation(f, f.offVariation, { kind: "PREREQUISITE_FAILED", prerequisiteKey: p.key });
        }
      }
    }
    if (ctx.key !== "") {
      for (const t of f.targets ?? []) {
        if (t.values.includes(ctx.key)) return this.variation(f, t.variation, { kind: "TARGET_MATCH" });
      }
    }
    const rules = f.rules ?? [];
    for (let i = 0; i < rules.length; i++) {
      const r = rules[i]!;
      if (this.clauses(r.clauses, ctx, true)) {
        const reason: Reason = { kind: "RULE_MATCH", ruleIndex: i };
        if (r.id) reason.ruleId = r.id;
        return this.serve(f, r.serve, ctx, reason);
      }
    }
    return this.serve(f, f.fallthrough, ctx, { kind: "FALLTHROUGH" });
  }

  serve(f: Flag, s: Serve, ctx: EvalContext, reason: Reason): EvalResult {
    if (s.variation !== undefined && s.variation !== null) return this.variation(f, s.variation, reason);
    const vars = s.rollout?.variations ?? [];
    if (s.rollout && vars.length > 0) {
      const { bucket: b } = bucket(ctx, f.key, f.salt, s.rollout.bucketBy);
      const withRollout: Reason = { ...reason, inRollout: true };
      let sum = 0;
      for (const wv of vars) {
        sum += wv.weight;
        if (b < sum) return this.variation(f, wv.variation, withRollout);
      }
      return this.variation(f, vars[vars.length - 1]!.variation, withRollout);
    }
    return errorResult("MALFORMED_FLAG");
  }

  clauses(cs: Clause[], ctx: EvalContext, allowSegments: boolean): boolean {
    return cs.every((c) => this.clause(c, ctx, allowSegments));
  }

  clause(c: Clause, ctx: EvalContext, allowSegments: boolean): boolean {
    const negate = c.negate === true;
    if (c.op === "segmentMatch") {
      if (!allowSegments) return false;
      const m = c.values.some((v) => {
        if (typeof v !== "string") return false;
        const s = this.rs.segments[v];
        return s !== undefined && this.segment(s, ctx);
      });
      return m !== negate;
    }
    const { ok, value } = getAttr(ctx, c.attribute ?? "");
    if (!ok) return false;
    const values: unknown[] = Array.isArray(value) ? value : [value];
    const m = values.some((a) => c.values.some((w) => matchOne(c.op, a, w)));
    return m !== negate;
  }

  segment(s: Segment, ctx: EvalContext): boolean {
    if (ctx.key !== "") {
      if ((s.included ?? []).includes(ctx.key)) return true;
      if ((s.excluded ?? []).includes(ctx.key)) return false;
    }
    for (const r of s.rules ?? []) {
      if (!this.clauses(r.clauses, ctx, false)) continue;
      if (r.weight === undefined || r.weight === null) return true;
      const { bucket: b, ok } = bucket(ctx, s.key, s.salt, r.bucketBy);
      if (ok && b < r.weight) return true;
    }
    return false;
  }
}

/** Evaluates flag `key` for `ctx`. Never throws; problems become an ERROR reason. */
export function evaluate(rs: Ruleset | null | undefined, key: string, ctx: EvalContext): EvalResult {
  if (!rs) return errorResult("CLIENT_NOT_READY");
  const f = Object.prototype.hasOwnProperty.call(rs.flags, key) ? rs.flags[key] : undefined;
  if (!f || f.archived) return errorResult("FLAG_NOT_FOUND");
  return new Evaluator(rs).flag(f, ctx, 0, []);
}

/** Evaluates every non-archived flag. */
export function evaluateAll(rs: Ruleset, ctx: EvalContext): Record<string, EvalResult> {
  const out: Record<string, EvalResult> = {};
  for (const [k, f] of Object.entries(rs.flags)) {
    if (!f.archived) out[k] = evaluate(rs, k, ctx);
  }
  return out;
}

/** Reports whether ctx is in segment `key`. */
export function matchesSegment(rs: Ruleset, key: string, ctx: EvalContext): boolean {
  const s = rs.segments[key];
  return s !== undefined && new Evaluator(rs).segment(s, ctx);
}
