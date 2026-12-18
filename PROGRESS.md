# Progress (handoff between build runs)

## Dec 18, run 2 (5:50 PM IST): live dashboard, rate limiting, SDK cache, React hooks

Done:
- Server: `X-Request-ID` middleware (accepts sane incoming IDs, else random; echoed; on every log line), per-SDK-key token-bucket rate limiting on `/sdk/v1/*` (`internal/ratelimit`, `FFS_SDK_RATE_LIMIT`=50/s, `FFS_SDK_RATE_BURST`=100, `429` + `Retry-After`), `ffs_sse_connections{env}`, `ffs_sdk_rate_limited_total{route}`, `ffs_admin_event_streams`.
- Admin change feed: hub `Watch()` watchers see every change in every env (slow watchers dropped); `GET /api/v1/events` SSE (`ready`, `change`). SSE writing shared by `startSSE`/`pumpSSE`.
- Dashboard: fetch-based SSE watcher with backoff (`web/src/api/events.ts`), `LiveProvider` invalidates only the affected queries, refetches everything after a reconnect, polls only while the stream is down; Live/Polling badge; "New environment" dialog in the env switcher.
- Go SDK: `Config.CacheFile` (atomic, coalesced writes; key fingerprint; served on restart while the server is unreachable; `FromCache()`), `NewFromFile`, `RateLimitedError` honouring `Retry-After`.
- TS SDK: `@ffs/sdk/react` entry (`FlagProvider`, `useFlag`, `useFlagDetail`, `useFlagsReady`, `useFlagClient`) on `useSyncExternalStore`; React is an optional peer dependency.
- `ffbench` spreads clients over several SDK keys (`-clients-per-key`, default 50) so the per-key limit does not throttle its 1,000-client connect burst; re-run: p50 8.7 ms / p99 21 ms (in-memory), in line with the README table.
- README: config, API (events, request IDs), Go cache file, React usage, testing notes, architecture diagram edge.

Test status (run 2 end): Go all packages pass with -race (in-memory; Postgres variants run in CI), golangci-lint 0 issues; TS SDK 65 vitest pass (+1 live-server integration in CI); web 23 vitest + 6 Playwright e2e pass; web/sdk lint + typecheck clean.

## Dec 18, run 1 (12:50 PM IST): backend, both SDKs, CI, dashboard

- `eval/` engine (14 operators, segments, prerequisites, murmur3 rollouts) with shared vectors passing in Go and TS; Postgres + memory stores with a contract suite; service layer with audit + optimistic versions; SSE hub; admin + SDK API; Go and TS SDKs; React dashboard; Dockerfile with web stage; 2-replica compose smoke; CI (go+pg, lint, sdk-ts, web+Playwright, compose); `cmd/ffbench`.
- End of run 1: Go 119 test cases, TS SDK 61 vitest, web 14 vitest + 4 Playwright.

## Next steps (run 3, final: 11:50 PM)

1. Polish pass: keyboard a11y of the targeting editor, flag list sort, rule "duplicate" button.
2. Optional: per-flag "last evaluated" insights from `/sdk/v1/evaluate`; TS SDK `Retry-After` handling (Go SDK already does it).
3. Refresh screenshots (Live badge) and confirm CI green; final README check.
