# Progress (handoff between build runs)

## Status: finished (Dec 18, run 3, 11:50 PM IST, final)

The Dec 18 slot is over; the build schedule moves on to sql-query-engine. Ideas left for later are listed under "Possible follow-ups".

Run 3 (final polish):
- Flag list: sortable Flag / Updated / On columns (`sortFlags` in `web/src/lib/targeting.ts`, `aria-sort` headers, choice kept in `localStorage` under `ffs.flagSort`; "updated" and "on" look at the selected environment, ties break on the key).
- Targeting editor: "Duplicate" button per rule (fresh rule id, deep-copied conditions and rollout), `Ctrl/⌘+S` saves from anywhere in the editor, `beforeunload` warning while there are unsaved edits.
- Tests: 4 unit (sort + duplicate), 2 component (sorting + persisted choice; duplicate + Ctrl+S PUT body), 1 Playwright e2e against the real server.
- Refreshed `docs/flags.png` (Live badge, sort headers); README dashboard and testing sections updated.

Test status (run 3 end): Go all packages pass with `-race` (in-memory; Postgres variants run in CI); TS SDK 66 vitest pass (+1 live-server integration in CI); web 29 vitest + 7 Playwright e2e pass; web typecheck + lint clean. No Go code changed this run (golangci-lint 0 issues at run 2).

## Improvement, Dec 22: usage insights and removal candidates

- `POST /sdk/v1/usage` (own rate-limit bucket) -> `internal/usage` recorder (in-memory sums, flush every `FFS_USAGE_FLUSH_INTERVAL`, hourly prune by `FFS_USAGE_RETENTION`) -> `flag_usage` hourly rollup (migration 0002). Named flags in `/sdk/v1/evaluate` count too; evaluate-all and the debugger do not.
- `internal/service/usage.go`: status per flag and environment (`active`, `launched`, `inactive`, `new`, `unknown`), per-flag series.
- SDKs: `sdk/go/ffclient/usage.go`, `sdk/ts/src/usage.ts`. A report in flight is never cancelled by close, because it would be sent again and counted twice.
- Dashboard: Evaluations column and "Removal candidates" filter, Usage tab (stacked columns + table), "code still asks for this flag" warning. Variation colors now come from `variationColor` in `web/src/lib/usage.ts` everywhere.

## Improvement, Dec 30: scheduled changes

- `scheduled_changes` table (migration 0003); `internal/service/schedule.go` (create, cancel, list, `RunDueChanges`); `internal/scheduler` polls it on every replica (`FFS_SCHEDULE_INTERVAL`).
- A change sets `enabled`, `fallthrough` or both on top of the targeting at run time. Claiming it and editing the flag share one transaction. Validation errors mark it `failed`; other errors leave it pending and hold back later changes to the same flag and environment.
- `ChangeSchedule` notices go to dashboards only (the hub ignores them for SDK streams). A flag with a pending change is never a removal candidate.
- Dashboard: Schedule tab, next change on the flag list, audit labels. `docs/schedule.png`.

## Possible follow-ups

1. Approval workflow for production; scheduling rule or target changes, not only on/off and the default rule.
2. Keyboard reordering of rules (Alt+↑/↓) and an undo for deleted rules.
3. Find a removal candidate's references in code (a CLI that greps a repository for flag keys).

## Dec 18, run 2 (5:50 PM IST): live dashboard, rate limiting, SDK cache, React hooks

Done:
- Server: `X-Request-ID` middleware (accepts sane incoming IDs, else random; echoed; on every log line), per-SDK-key token-bucket rate limiting on `/sdk/v1/*` (`internal/ratelimit`, `FFS_SDK_RATE_LIMIT`=50/s, `FFS_SDK_RATE_BURST`=100, `429` + `Retry-After`), `ffs_sse_connections{env}`, `ffs_sdk_rate_limited_total{route}`, `ffs_admin_event_streams`.
- Admin change feed: hub `Watch()` watchers see every change in every env (slow watchers dropped); `GET /api/v1/events` SSE (`ready`, `change`). SSE writing shared by `startSSE`/`pumpSSE`.
- Dashboard: fetch-based SSE watcher with backoff (`web/src/api/events.ts`), `LiveProvider` invalidates only the affected queries, refetches everything after a reconnect, polls only while the stream is down; Live/Polling badge; "New environment" dialog in the env switcher.
- Go SDK: `Config.CacheFile` (atomic, coalesced writes; key fingerprint; served on restart while the server is unreachable; `FromCache()`), `NewFromFile`, `RateLimitedError` honouring `Retry-After` (TS SDK too).
- TS SDK: `@ffs/sdk/react` entry (`FlagProvider`, `useFlag`, `useFlagDetail`, `useFlagsReady`, `useFlagClient`) on `useSyncExternalStore`; React is an optional peer dependency.
- `ffbench` spreads clients over several SDK keys (`-clients-per-key`, default 50) so the per-key limit does not throttle its 1,000-client connect burst; re-run: p50 8.7 ms / p99 21 ms (in-memory), in line with the README table.
- README: config, API (events, request IDs), Go cache file, React usage, testing notes, architecture diagram edge.

Test status (run 2 end): Go all packages pass with -race (in-memory; Postgres variants run in CI), golangci-lint 0 issues; TS SDK 66 vitest pass (+1 live-server integration in CI); web 23 vitest + 6 Playwright e2e pass; web/sdk lint + typecheck clean.

## Dec 18, run 1 (12:50 PM IST): backend, both SDKs, CI, dashboard

- `eval/` engine (14 operators, segments, prerequisites, murmur3 rollouts) with shared vectors passing in Go and TS; Postgres + memory stores with a contract suite; service layer with audit + optimistic versions; SSE hub; admin + SDK API; Go and TS SDKs; React dashboard; Dockerfile with web stage; 2-replica compose smoke; CI (go+pg, lint, sdk-ts, web+Playwright, compose); `cmd/ffbench`.
- End of run 1: Go 119 test cases, TS SDK 61 vitest, web 14 vitest + 4 Playwright.

## Plan written at the end of run 2 (done in run 3)

1. Polish pass: keyboard a11y of the targeting editor, flag list sort, rule "duplicate" button.
2. Optional: per-flag "last evaluated" insights from `/sdk/v1/evaluate`.
3. Refresh screenshots (Live badge) and confirm CI green; final README check.
