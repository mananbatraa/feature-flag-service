import { describe, expect, it } from "vitest";
import { bucketLabel, bySeries, formatCount, isRemovalCandidate, niceMax, seriesOf, variationColor } from "../src/lib/usage";

describe("usage helpers", () => {
  const vars = [{ value: true, name: "On" }, { value: false }];

  it("keeps a variation's color whichever series are present", () => {
    const s = seriesOf([{ variation: null, count: 1 }, { variation: 1, count: 2 }], vars);
    expect(s.map((x) => x.label)).toEqual(["false", "Code default"]);
    expect(s[0]!.color).toBe(variationColor(1));
  });

  it("folds variations past the palette into one series", () => {
    const counts = [8, 9, 10].map((variation) => ({ variation, count: 2 }));
    expect([...bySeries(counts)]).toEqual([["other", 6]]);
    expect(seriesOf(counts, []).map((s) => s.label)).toEqual(["Other variations"]);
  });

  it("picks round axis limits that cover the data and halve cleanly", () => {
    for (const [max, want] of [[0, 2], [1, 2], [3, 4], [5, 6], [9, 10], [11, 20], [100, 100], [430, 600], [900, 1000]] as const) expect(niceMax(max)).toBe(want);
  });

  it("formats counts and buckets", () => {
    expect([formatCount(9999), formatCount(12_345), formatCount(4_200_000)]).toEqual(["9,999", "12.3K", "4.2M"]);
    expect(bucketLabel("2026-12-22T00:00:00Z", "day")).toBe("Dec 22"); // the UTC day in every time zone
    expect(["active", "launched", "inactive", "new", "unknown"].filter((s) => isRemovalCandidate(s as never))).toEqual(["launched", "inactive"]);
  });
});
