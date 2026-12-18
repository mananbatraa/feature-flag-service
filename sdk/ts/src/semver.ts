/** Semantic version parsing and precedence, matching eval/semver.go. */
export interface SemVer {
  major: number;
  minor: number;
  patch: number;
  pre: string[];
}

const numeric = /^[0-9]+$/;

export function parseSemver(input: string): SemVer | null {
  let s = input.trim();
  if (s.startsWith("v")) s = s.slice(1);
  const plus = s.indexOf("+");
  if (plus >= 0) s = s.slice(0, plus);
  let pre = "";
  const dash = s.indexOf("-");
  if (dash >= 0) {
    pre = s.slice(dash + 1);
    s = s.slice(0, dash);
    if (pre === "") return null;
  }
  const parts = s.split(".");
  if (parts.length === 0 || parts.length > 3) return null;
  const nums = [0, 0, 0];
  for (let i = 0; i < parts.length; i++) {
    const p = parts[i]!;
    if (!numeric.test(p) || (p.length > 1 && p[0] === "0")) return null;
    nums[i] = Number(p);
    if (!Number.isSafeInteger(nums[i])) return null;
  }
  const ids = pre === "" ? [] : pre.split(".");
  if (ids.some((id) => id === "")) return null;
  return { major: nums[0]!, minor: nums[1]!, patch: nums[2]!, pre: ids };
}

const cmp = (a: number, b: number) => (a < b ? -1 : a > b ? 1 : 0);

export function compareSemver(a: SemVer, b: SemVer): number {
  const c = cmp(a.major, b.major) || cmp(a.minor, b.minor) || cmp(a.patch, b.patch);
  if (c !== 0) return c;
  if (a.pre.length === 0 && b.pre.length === 0) return 0;
  if (a.pre.length === 0) return 1;
  if (b.pre.length === 0) return -1;
  for (let i = 0; i < a.pre.length && i < b.pre.length; i++) {
    const x = a.pre[i]!;
    const y = b.pre[i]!;
    const xn = numeric.test(x);
    const yn = numeric.test(y);
    if (xn && yn) {
      const d = cmp(Number(x), Number(y));
      if (d !== 0) return d;
    } else if (xn) {
      return -1;
    } else if (yn) {
      return 1;
    } else if (x !== y) {
      // Go's strings.Compare orders by bytes; for ASCII identifiers that is
      // the same as comparing UTF-16 code units.
      return x < y ? -1 : 1;
    }
  }
  return cmp(a.pre.length, b.pre.length);
}
