import { describe, expect, it } from "vitest";
import { staleKeys } from "../src/api/events";
import { defaultRunAt, describeChange, timeUntil, toLocalInput } from "../src/lib/schedule";

const variations = [{ value: true, name: "On" }, { value: false, name: "Off" }];

describe("schedule helpers", () => {
  it("round-trips a local time through the datetime input", () => {
    const d = new Date(2026, 0, 5, 7, 4);
    expect(toLocalInput(d)).toBe("2026-01-05T07:04");
    expect(new Date(toLocalInput(d)).getTime()).toBe(d.getTime());
  });

  it("suggests a full hour 30 to 90 minutes ahead", () => {
    expect(defaultRunAt(new Date(2026, 0, 5, 7, 29))).toEqual(new Date(2026, 0, 5, 8, 0));
    expect(defaultRunAt(new Date(2026, 0, 5, 23, 31))).toEqual(new Date(2026, 0, 6, 1, 0));
  });

  it("describes changes", () => {
    expect(describeChange({ enabled: false }, variations)).toBe("Turn off");
    expect(describeChange({ fallthrough: { variation: 1 } }, variations)).toBe("Default rule: Off");
    expect(describeChange({ enabled: true, fallthrough: { rollout: { variations: [{ variation: 0, weight: 2500 }, { variation: 1, weight: 97500 }] } } }, variations)).toBe("Turn on, default rule: 2.5% On / 97.5% Off");
  });

  it("counts down", () => {
    const at = (s: number) => new Date(s * 1000).toISOString();
    expect([-5, 30, 300, 7200, 200_000].map((s) => timeUntil(at(s), 0))).toEqual(["now", "in under a minute", "in 5m", "in 2h", "in 2d"]);
  });

  it("refreshes schedules on a schedule notice", () => {
    expect(staleKeys({ env: "dev", kind: "schedule", key: "f", envVersion: 0 })).toEqual([["schedule"], ["audit"]]);
  });
});
