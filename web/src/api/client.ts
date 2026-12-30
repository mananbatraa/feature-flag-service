import type { APIKey, AuditEntry, EnvConfig, Environment, EnvUsage, EvalResult, Flag, FlagSchedule, FlagUsage, Kind, Prerequisite, Problem, Rule, ScheduledChange, Segment, SegmentRule, Serve, Target, Variation } from "./types";

const TOKEN_KEY = "ffs.adminToken";

export const auth = {
  get: () => localStorage.getItem(TOKEN_KEY),
  set: (t: string) => localStorage.setItem(TOKEN_KEY, t),
  clear: () => localStorage.removeItem(TOKEN_KEY),
};

/** An error response from the API, with field-level problems for 422s. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    readonly problems: Problem[] = [],
  ) {
    super(message);
    this.name = "ApiError";
  }

  get isStale() {
    return this.code === "stale";
  }
}

let onUnauthorized: () => void = () => {};
export const setUnauthorizedHandler = (fn: () => void) => {
  onUnauthorized = fn;
};

export async function request<T>(method: string, path: string, body?: unknown, token = auth.get()): Promise<T> {
  const res = await fetch(path, {
    method,
    headers: { Authorization: `Bearer ${token ?? ""}`, ...(body === undefined ? {} : { "Content-Type": "application/json" }) },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (res.status === 204) return undefined as T;
  const text = await res.text();
  let data: unknown = undefined;
  try {
    data = text ? JSON.parse(text) : undefined;
  } catch {
    /* not JSON */
  }
  if (!res.ok) {
    const err = (data as { error?: { code?: string; message?: string; problems?: Problem[] } } | undefined)?.error;
    if (res.status === 401) onUnauthorized();
    throw new ApiError(res.status, err?.code ?? "http_" + res.status, err?.message ?? (text || res.statusText), err?.problems ?? []);
  }
  return data as T;
}

const enc = encodeURIComponent;

export interface CreateFlagInput {
  key: string;
  name?: string;
  description?: string;
  kind: Kind;
  variations?: Variation[];
  tags?: string[];
}

export interface ConfigInput {
  enabled: boolean;
  offVariation: number;
  fallthrough: Serve;
  targets: Target[];
  rules: Rule[];
  prerequisites: Prerequisite[];
  version: number;
  comment?: string;
}

export interface ScheduleInput {
  runAt: string;
  enabled?: boolean;
  fallthrough?: Serve;
  comment?: string;
}

export interface SegmentInput {
  key: string;
  name?: string;
  description?: string;
  included: string[];
  excluded: string[];
  rules: SegmentRule[];
  version?: number;
  comment?: string;
}

export interface AuditQuery {
  resourceType?: string;
  resourceKey?: string;
  env?: string;
  actor?: string;
  before?: string;
  limit?: number;
}

export const api = {
  me: (token?: string) => request<{ actor: string }>("GET", "/api/v1/me", undefined, token ?? auth.get()),
  environments: () => request<{ items: Environment[] }>("GET", "/api/v1/environments").then((r) => r.items),
  createEnvironment: (key: string, name: string, color: string) => request<Environment>("POST", "/api/v1/environments", { key, name, color }),

  flags: (archived = false) => request<{ items: Flag[] }>("GET", `/api/v1/flags${archived ? "?archived=true" : ""}`).then((r) => r.items),
  flag: (key: string) => request<Flag>("GET", `/api/v1/flags/${enc(key)}`),
  createFlag: (input: CreateFlagInput) => request<Flag>("POST", "/api/v1/flags", input),
  updateFlag: (key: string, patch: { name?: string; description?: string; tags?: string[]; variations?: Variation[]; comment?: string }) =>
    request<Flag>("PATCH", `/api/v1/flags/${enc(key)}`, patch),
  archiveFlag: (key: string, archived: boolean) => request<Flag>("POST", `/api/v1/flags/${enc(key)}/${archived ? "archive" : "restore"}`),
  deleteFlag: (key: string) => request<void>("DELETE", `/api/v1/flags/${enc(key)}`),
  toggle: (key: string, env: string, enabled: boolean, comment?: string) =>
    request<EnvConfig>("POST", `/api/v1/flags/${enc(key)}/environments/${enc(env)}/toggle`, { enabled, comment }),
  updateConfig: (key: string, env: string, input: ConfigInput) => request<EnvConfig>("PUT", `/api/v1/flags/${enc(key)}/environments/${enc(env)}`, input),

  flagSchedule: (key: string) => request<FlagSchedule>("GET", `/api/v1/flags/${enc(key)}/schedule`),
  envSchedule: (env: string) => request<{ items: ScheduledChange[] }>("GET", `/api/v1/environments/${enc(env)}/schedule`).then((r) => r.items),
  scheduleChange: (key: string, env: string, input: ScheduleInput) => request<ScheduledChange>("POST", `/api/v1/flags/${enc(key)}/environments/${enc(env)}/schedule`, input),
  cancelScheduled: (key: string, id: string) => request<void>("DELETE", `/api/v1/flags/${enc(key)}/schedule/${enc(id)}`),

  envUsage: (env: string, days = 7) => request<EnvUsage>("GET", `/api/v1/environments/${enc(env)}/usage?days=${days}`),
  flagUsage: (key: string, days = 7) => request<FlagUsage>("GET", `/api/v1/flags/${enc(key)}/usage?days=${days}`),

  segments: (env: string) => request<{ items: Segment[] }>("GET", `/api/v1/environments/${enc(env)}/segments`).then((r) => r.items),
  createSegment: (env: string, input: SegmentInput) => request<Segment>("POST", `/api/v1/environments/${enc(env)}/segments`, input),
  updateSegment: (env: string, input: SegmentInput) => request<Segment>("PUT", `/api/v1/environments/${enc(env)}/segments/${enc(input.key)}`, input),
  deleteSegment: (env: string, key: string) => request<void>("DELETE", `/api/v1/environments/${enc(env)}/segments/${enc(key)}`),

  keys: (env: string) => request<{ items: APIKey[] }>("GET", `/api/v1/environments/${enc(env)}/keys`).then((r) => r.items),
  createKey: (env: string, name: string) => request<APIKey & { secret: string }>("POST", `/api/v1/environments/${enc(env)}/keys`, { name }),
  revokeKey: (env: string, id: string) => request<void>("DELETE", `/api/v1/environments/${enc(env)}/keys/${enc(id)}`),

  audit: (q: AuditQuery) => {
    const params = new URLSearchParams();
    for (const [k, v] of Object.entries(q)) if (v !== undefined && v !== "") params.set(k, String(v));
    return request<{ items: AuditEntry[]; nextBefore: string }>("GET", `/api/v1/audit?${params}`);
  },

  evaluate: (env: string, context: unknown, flags?: string[]) =>
    request<{ results: Record<string, EvalResult>; version: number }>("POST", `/api/v1/environments/${enc(env)}/evaluate`, { context, flags }),
};
