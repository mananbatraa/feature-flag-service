import { describe, expect, it } from "vitest";
import { compareSemver, evaluate, matchesSegment, parseSemver, type Flag, type Ruleset } from "../src/index.js";

const boolFlag = (key: string, extra: Partial<Flag> = {}): Flag => ({
  key,
  kind: "boolean",
  variations: [{ value: true }, { value: false }],
  enabled: true,
  offVariation: 1,
  fallthrough: { variation: 1 },
  salt: "salt-" + key,
  version: 1,
  ...extra,
});

const rollout = (pct: number) => ({ variations: [{ variation: 0, weight: pct * 1000 }, { variation: 1, weight: 100000 - pct * 1000 }] });

describe("rollouts", () => {
  it("serves about the configured percentage", () => {
    const rs: Ruleset = { environment: "t", version: 1, flags: { f: boolFlag("f", { fallthrough: { rollout: rollout(30) } }) }, segments: {} };
    let on = 0;
    const n = 20000;
    for (let i = 0; i < n; i++) if (evaluate(rs, "f", { key: `ctx-${i}` }).variation === 0) on++;
    expect(Math.abs(on / n - 0.3)).toBeLessThan(0.015);
  });

  it("is sticky when the rollout grows", () => {
    const at = (pct: number) => {
      const rs: Ruleset = { environment: "t", version: 1, flags: { f: boolFlag("f", { fallthrough: { rollout: rollout(pct) } }) }, segments: {} };
      const s = new Set<string>();
      for (let i = 0; i < 5000; i++) if (evaluate(rs, "f", { key: `u${i}` }).variation === 0) s.add(`u${i}`);
      return s;
    };
    const small = at(10);
    const large = at(25);
    for (const k of small) expect(large.has(k)).toBe(true);
    expect(large.size).toBeGreaterThan(small.size);
  });
});

describe("edge cases", () => {
  it("does not treat inherited properties as flags", () => {
    const rs: Ruleset = { environment: "t", version: 1, flags: {}, segments: {} };
    expect(evaluate(rs, "toString", { key: "u" }).reason.errorKind).toBe("FLAG_NOT_FOUND");
    expect(evaluate(null, "x", { key: "u" }).reason.errorKind).toBe("CLIENT_NOT_READY");
  });

  it("ignores invalid regular expressions", () => {
    const rs: Ruleset = {
      environment: "t",
      version: 1,
      flags: { f: boolFlag("f", { rules: [{ id: "r", clauses: [{ attribute: "x", op: "matches", values: ["("] }], serve: { variation: 0 } }] }) },
      segments: {},
    };
    expect(evaluate(rs, "f", { key: "u", attributes: { x: "(" } }).reason.kind).toBe("FALLTHROUGH");
  });

  it("does not let segments reference segments", () => {
    const rs: Ruleset = {
      environment: "t",
      version: 1,
      flags: {},
      segments: {
        inner: { key: "inner", included: ["u"], salt: "", version: 1 },
        outer: { key: "outer", rules: [{ id: "r", clauses: [{ op: "segmentMatch", values: ["inner"] }] }], salt: "", version: 1 },
      },
    };
    expect(matchesSegment(rs, "inner", { key: "u" })).toBe(true);
    expect(matchesSegment(rs, "outer", { key: "u" })).toBe(false);
  });
});

describe("semver", () => {
  it("orders by semver precedence", () => {
    const order = ["1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.1", "1.1", "2"];
    for (let i = 0; i + 1 < order.length; i++) {
      const a = parseSemver(order[i]!)!;
      const b = parseSemver(order[i + 1]!)!;
      expect(compareSemver(a, b)).toBe(-1);
      expect(compareSemver(b, a)).toBe(1);
    }
    expect(compareSemver(parseSemver("1.2.3+build.5")!, parseSemver("v1.2.3")!)).toBe(0);
  });

  it.each(["", "1.2.3.4", "01.2.3", "1.x", "1.2.3-", "1.2.3-a..b", "-1"])("rejects %j", (bad) => {
    expect(parseSemver(bad)).toBeNull();
  });
});
