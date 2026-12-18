import { describe, expect, it } from "vitest";
import type { EnvConfig, Variation } from "../src/api/types";
import { diffLines } from "../src/components/AuditList";
import { describeServe, duplicateRule, FormError, fromForm, percentToWeight, segmentRulesFromForm, serveToForm, sortFlags, toForm, weightToPercent } from "../src/lib/targeting";

const vars: Variation[] = [{ value: true, name: "On" }, { value: false, name: "Off" }];

const config: EnvConfig = {
  enabled: true,
  offVariation: 1,
  fallthrough: { rollout: { variations: [{ variation: 0, weight: 33333 }, { variation: 1, weight: 66667 }] } },
  targets: [{ variation: 0, values: ["qa-1", "qa-2"] }],
  rules: [
    {
      id: "r1",
      description: "staff",
      clauses: [
        { attribute: "email", op: "endsWith", values: ["@example.com"] },
        { attribute: "age", op: "greaterThanOrEqual", values: [18] },
        { attribute: "tier", op: "in", values: [1, 2], negate: true },
        { op: "segmentMatch", values: ["beta"] },
      ],
      serve: { variation: 0 },
    },
  ],
  prerequisites: [{ key: "other", variation: 0 }],
  salt: "s",
  version: 7,
  updatedAt: "",
};

describe("targeting form", () => {
  it("round-trips a config through the form", () => {
    const form = toForm(config, vars);
    expect(form.targets).toEqual(["qa-1, qa-2", ""]);
    expect(form.fallthrough).toMatchObject({ mode: "rollout", percents: ["33.333", "66.667"] });
    expect(form.rules[0]!.clauses[2]).toEqual({ attribute: "tier", op: "in", values: "1, 2", valueType: "number", negate: true });
    const out = fromForm(form, 7, "why");
    expect(out).toEqual({
      enabled: true,
      offVariation: 1,
      fallthrough: config.fallthrough,
      targets: config.targets,
      rules: config.rules,
      prerequisites: config.prerequisites,
      version: 7,
      comment: "why",
    });
  });

  it("reports every problem with server-style field paths", () => {
    const form = toForm(config, vars);
    form.fallthrough.percents = ["50", "40"];
    form.targets = ["a, b", "b"];
    form.rules[0]!.clauses[1]!.values = "eighteen";
    form.rules[0]!.clauses[0]!.attribute = " ";
    form.rules.push({ id: "r2", description: "", clauses: [], serve: serveToForm({ variation: 1 }, 2) });
    try {
      fromForm(form, 1, "");
      expect.unreachable();
    } catch (e) {
      expect(e).toBeInstanceOf(FormError);
      expect((e as FormError).problems.map((p) => p.field)).toEqual([
        "targets[1]",
        "rules[0].clauses[0].attribute",
        "rules[0].clauses[1].values",
        "rules[1].clauses",
        "fallthrough.rollout",
      ]);
    }
  });

  it("parses typed values for in, dates and booleans", () => {
    const form = toForm({ ...config, rules: [] }, vars);
    form.rules = [
      {
        id: "x",
        description: "",
        serve: serveToForm({ variation: 0 }, 2),
        clauses: [
          { attribute: "beta", op: "in", values: "true", valueType: "boolean", negate: false },
          { attribute: "signup", op: "after", values: "1767225600000, 2026-01-01T00:00:00Z", valueType: "text", negate: false },
          { attribute: "plan", op: "in", values: "pro,\nenterprise", valueType: "text", negate: false },
        ],
      },
    ];
    const out = fromForm(form, 1, "");
    expect(out.rules[0]!.clauses.map((c) => c.values)).toEqual([[true], [1767225600000, "2026-01-01T00:00:00Z"], ["pro", "enterprise"]]);
  });

  it("converts between percentages and weights without drift", () => {
    expect(percentToWeight("12.345")).toBe(12345);
    expect(weightToPercent(12345)).toBe("12.345");
    expect(percentToWeight("100")).toBe(100000);
    const even = serveToForm({ variation: 0 }, 3).percents;
    expect(even.reduce((a, p) => a + percentToWeight(p), 0)).toBe(100000);
  });

  it("describes serves for the flag list", () => {
    expect(describeServe({ variation: 1 }, vars)).toBe("Off");
    expect(describeServe(config.fallthrough, vars)).toBe("33.333% On / 66.667% Off");
  });

  it("validates segment rules", () => {
    expect(segmentRulesFromForm([{ id: "a", clauses: [{ attribute: "plan", op: "in", values: "free", valueType: "text", negate: false }], percent: "12.5", bucketBy: "" }])).toEqual([
      { id: "a", clauses: [{ attribute: "plan", op: "in", values: ["free"] }], weight: 12500 },
    ]);
    expect(() => segmentRulesFromForm([{ id: "a", clauses: [], percent: "120", bucketBy: "" }])).toThrow(FormError);
  });
});

describe("diffLines", () => {
  it("marks only changed lines", () => {
    const { left, right } = diffLines(["{", '  "a": 1,', '  "b": 2', "}"], ["{", '  "a": 1,', '  "b": 3', "}"]);
    expect(left.filter((l) => l.del).map((l) => l.text)).toEqual(['  "b": 2']);
    expect(right.filter((l) => l.add).map((l) => l.text)).toEqual(['  "b": 3']);
  });
});

describe("sortFlags", () => {
  const f = (key: string, name: string, updatedAt: string, enabled: boolean) => ({
    key,
    name,
    updatedAt: "2026-01-01T00:00:00Z",
    environments: { production: { enabled, updatedAt } },
  });
  const flags = [
    f("b-flag", "beta 10", "2026-03-01T00:00:00Z", true),
    f("a-flag", "Alpha", "2026-02-01T00:00:00Z", false),
    f("c-flag", "beta 9", "2026-04-01T00:00:00Z", false),
  ];
  const keys = (xs: { key: string }[]) => xs.map((x) => x.key);

  it("sorts by name case-insensitively with numeric collation", () => {
    expect(keys(sortFlags(flags, { by: "name", dir: "asc" }, "production"))).toEqual(["a-flag", "c-flag", "b-flag"]);
    expect(keys(sortFlags(flags, { by: "name", dir: "desc" }, "production"))).toEqual(["b-flag", "c-flag", "a-flag"]);
  });

  it("sorts by key and by last update in the chosen environment", () => {
    expect(keys(sortFlags(flags, { by: "key", dir: "asc" }, "production"))).toEqual(["a-flag", "b-flag", "c-flag"]);
    expect(keys(sortFlags(flags, { by: "updated", dir: "desc" }, "production"))).toEqual(["c-flag", "b-flag", "a-flag"]);
  });

  it("sorts by on/off status with the key as a stable tie-break and does not mutate its input", () => {
    const before = keys(flags);
    expect(keys(sortFlags(flags, { by: "status", dir: "desc" }, "production"))).toEqual(["b-flag", "c-flag", "a-flag"]);
    expect(keys(sortFlags(flags, { by: "status", dir: "asc" }, "staging"))).toEqual(["a-flag", "b-flag", "c-flag"]);
    expect(keys(flags)).toEqual(before);
  });
});

describe("duplicateRule", () => {
  it("copies conditions and serve with a fresh id, without sharing arrays", () => {
    const form = toForm(config, vars);
    const r = form.rules[0]!;
    const copy = duplicateRule(r);
    expect(copy.id).not.toBe(r.id);
    expect(copy.description).toBe("staff (copy)");
    expect(copy.clauses).toEqual(r.clauses);
    expect(copy.clauses[0]).not.toBe(r.clauses[0]);
    copy.serve.percents[0] = "99";
    expect(r.serve.percents[0]).not.toBe("99");
    expect(fromForm({ ...form, rules: [r, copy] }, 1, "").rules?.length).toBe(2);
  });
});
