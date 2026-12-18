import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { bucket, evaluate, murmur3, type EvalContext, type Ruleset } from "../src/index.js";

const root = fileURLToPath(new URL("../../../testdata/", import.meta.url));

interface VectorFile {
  murmur3: { input: string; hash: number }[];
  ruleset: Ruleset;
  cases: { name: string; flag: string; context: EvalContext; expect: unknown }[];
}

interface BucketVector {
  key: string;
  salt: string;
  bucketBy?: string;
  context: EvalContext;
  bucket: number;
  ok: boolean;
}

const vectors = JSON.parse(readFileSync(root + "eval-vectors.json", "utf8")) as VectorFile;
const buckets = JSON.parse(readFileSync(root + "bucket-vectors.json", "utf8")) as BucketVector[];

describe("shared vectors (parity with the Go engine)", () => {
  it.each(vectors.murmur3)("murmur3($input)", ({ input, hash }) => {
    expect(murmur3(input)).toBe(hash);
  });

  it.each(vectors.cases)("$name", ({ flag, context, expect: want }) => {
    // Round-trip through JSON like the Go test does, so undefined fields
    // compare the same as omitted ones.
    expect(JSON.parse(JSON.stringify(evaluate(vectors.ruleset, flag, context)))).toEqual(want);
  });

  it(`matches ${buckets.length} Go-generated buckets`, () => {
    expect(buckets.length).toBeGreaterThan(40);
    for (const v of buckets) {
      expect(bucket(v.context, v.key, v.salt, v.bucketBy), JSON.stringify(v)).toEqual({ bucket: v.bucket, ok: v.ok });
    }
  });
});
