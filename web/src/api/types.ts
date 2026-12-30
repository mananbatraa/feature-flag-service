export type Kind = "boolean" | "string" | "number" | "json";
export type JSONValue = null | boolean | number | string | JSONValue[] | { [key: string]: JSONValue };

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

export interface Variation {
  value: JSONValue;
  name?: string;
  description?: string;
}

export interface WeightedVariation {
  variation: number;
  weight: number;
}

export interface Serve {
  variation?: number;
  rollout?: { bucketBy?: string; variations: WeightedVariation[] };
}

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

export interface Target {
  variation: number;
  values: string[];
}

export interface Prerequisite {
  key: string;
  variation: number;
}

export interface Environment {
  key: string;
  name: string;
  color?: string;
  version: number;
  createdAt: string;
}

export interface EnvConfig {
  enabled: boolean;
  offVariation: number;
  fallthrough: Serve;
  targets: Target[] | null;
  rules: Rule[] | null;
  prerequisites: Prerequisite[] | null;
  salt: string;
  version: number;
  updatedAt: string;
}

export interface Flag {
  key: string;
  name: string;
  description: string;
  kind: Kind;
  variations: Variation[];
  tags: string[] | null;
  archived: boolean;
  createdAt: string;
  updatedAt: string;
  environments: Record<string, EnvConfig>;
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
  included: string[] | null;
  excluded: string[] | null;
  rules: SegmentRule[] | null;
  salt: string;
  version: number;
  env: string;
  createdAt: string;
  updatedAt: string;
}

export interface APIKey {
  id: string;
  env: string;
  name: string;
  prefix: string;
  createdAt: string;
  revokedAt?: string;
}

export interface AuditEntry {
  id: number;
  at: string;
  actor: string;
  action: string;
  resourceType: string;
  resourceKey: string;
  env?: string;
  comment?: string;
  before?: unknown;
  after?: unknown;
}

export interface Problem {
  field: string;
  message: string;
}

export interface Reason {
  kind: string;
  ruleIndex?: number;
  ruleId?: string;
  prerequisiteKey?: string;
  inRollout?: boolean;
  errorKind?: string;
}

export interface EvalResult {
  value: JSONValue;
  variation: number | null;
  reason: Reason;
}

/** variation null: the caller got the default value written in its code. */
export interface VariationCount {
  variation: number | null;
  count: number;
}

export interface ScheduledChange {
  id: string;
  flag: string;
  env: string;
  runAt: string;
  /** Absent: the change leaves the flag on or off as it is. */
  enabled?: boolean;
  /** Absent: the change keeps the default rule. */
  fallthrough?: Serve;
  comment?: string;
  status: "pending" | "applied" | "failed" | "cancelled";
  error?: string;
  createdBy: string;
  createdAt: string;
  finishedAt?: string;
}

export interface FlagSchedule {
  pending: ScheduledChange[];
  finished: ScheduledChange[];
}

export type UsageStatus = "active" | "launched" | "inactive" | "new" | "unknown";

export interface FlagUsageSummary {
  flag: string;
  status: UsageStatus;
  total: number;
  lastEvaluatedAt: string | null;
  variations: VariationCount[];
}

export interface EnvUsage {
  environment: string;
  days: number;
  reportingSince: string | null;
  items: FlagUsageSummary[];
}

export interface UsageBucket {
  start: string;
  counts: VariationCount[];
}

export interface FlagUsage {
  days: number;
  interval: "hour" | "day";
  environments: Record<string, FlagUsageSummary & { series: UsageBucket[] }>;
}

export const TOTAL_WEIGHT = 100000;
