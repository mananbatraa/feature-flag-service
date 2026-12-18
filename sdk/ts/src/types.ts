/** Wire types shared with the server (see eval/types.go). */

export type Kind = "boolean" | "string" | "number" | "json";

export type JSONValue = null | boolean | number | string | JSONValue[] | { [key: string]: JSONValue };

export interface Variation {
  value: JSONValue;
  name?: string;
  description?: string;
}

export interface WeightedVariation {
  variation: number;
  weight: number;
}

export interface Rollout {
  bucketBy?: string;
  variations: WeightedVariation[];
}

export interface Serve {
  variation?: number;
  rollout?: Rollout;
}

export interface Target {
  variation: number;
  values: string[];
}

export type Op =
  | "in"
  | "startsWith"
  | "endsWith"
  | "contains"
  | "matches"
  | "lessThan"
  | "lessThanOrEqual"
  | "greaterThan"
  | "greaterThanOrEqual"
  | "before"
  | "after"
  | "semVerEqual"
  | "semVerLessThan"
  | "semVerGreaterThan"
  | "segmentMatch";

export interface Clause {
  attribute?: string;
  op: Op;
  values: JSONValue[];
  negate?: boolean;
}

export interface Rule {
  id: string;
  description?: string;
  clauses: Clause[];
  serve: Serve;
}

export interface Prerequisite {
  key: string;
  variation: number;
}

export interface Flag {
  key: string;
  kind: Kind;
  variations: Variation[];
  enabled: boolean;
  offVariation: number;
  fallthrough: Serve;
  targets?: Target[] | null;
  rules?: Rule[] | null;
  prerequisites?: Prerequisite[] | null;
  salt: string;
  version: number;
  archived?: boolean;
}

export interface SegmentRule {
  id: string;
  clauses: Clause[];
  weight?: number;
  bucketBy?: string;
}

export interface Segment {
  key: string;
  name?: string;
  description?: string;
  included?: string[] | null;
  excluded?: string[] | null;
  rules?: SegmentRule[] | null;
  salt: string;
  version: number;
}

export interface Ruleset {
  environment: string;
  version: number;
  flags: Record<string, Flag>;
  segments: Record<string, Segment>;
}

/** The subject a flag is evaluated for. */
export interface EvalContext {
  key: string;
  attributes?: Record<string, unknown>;
}

export type ReasonKind = "OFF" | "TARGET_MATCH" | "RULE_MATCH" | "FALLTHROUGH" | "PREREQUISITE_FAILED" | "ERROR";

export type ErrorKind = "FLAG_NOT_FOUND" | "MALFORMED_FLAG" | "WRONG_TYPE" | "CLIENT_NOT_READY";

export interface Reason {
  kind: ReasonKind;
  ruleIndex?: number;
  ruleId?: string;
  prerequisiteKey?: string;
  inRollout?: boolean;
  errorKind?: ErrorKind;
}

export interface EvalResult {
  value: JSONValue;
  variation: number | null;
  reason: Reason;
}

/** Sum of all rollout weights: weights are thousandths of a percent. */
export const TOTAL_WEIGHT = 100000;
