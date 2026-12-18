# Progress (handoff between build runs)

## Dec 18, run 1 (12:50 PM IST): backend, both SDKs, CI

Done:
- `eval/`: model, evaluation engine (targets, rules with 14 operators, segments, prerequisites with cycle/depth guard, murmur3 rollouts), validation with field paths, fuzz test. Shared vectors in `testdata/` (34 cases + generated buckets).
- `internal/store`: Postgres (pgx, embedded migrations, LISTEN/NOTIFY, savepoint inserts) and memory stores; contract suite `storetest` passes on both.
- `internal/service`: environments, flags (create/update/archive/delete), per-env targeting with optimistic versions, toggles, segments, SDK keys (sha256-hashed, revocable), audit log with before/after, demo seed.
- `internal/stream`: per-env ruleset cache, ordered change application, SSE fan-out, slow-consumer drop, resync after listener reconnect, key revocation closes streams.
- `internal/api`: admin API, SDK API (ruleset w/ ETag, SSE stream, evaluate), CORS, metrics, health, static SPA hosting.
- `sdk/go/ffclient`: streaming client, reconnect with backoff+jitter, idle watchdog, typed getters, OnChange, offline mode.
- `sdk/ts`: TS port of the engine (passes the shared vectors), fetch-based SSE, reconnect/watchdog, bootstrap + cache, integration test vs live server (200-user parity with server evaluation).
- CI: go (race, Postgres service, fuzz, bench smoke), golangci-lint, sdk-ts (lint, typecheck, vitest, build, live integration), compose smoke (2 replicas, LISTEN/NOTIFY fan-out).
- `cmd/ffbench` + README benchmark tables (1,000 SSE clients: p50 ~6-9 ms).

Test status (run 1 end): Go 119 test cases (incl. subtests; Postgres variants need FFS_TEST_DATABASE_URL) all pass with -race; golangci-lint 0 issues; TS SDK 61 vitest pass (+1 live-server integration, passes locally).

Also done in run 1 (later):
- `web/` dashboard: login, env switcher, flag list + toggles, create dialog, targeting editor (prereqs, targets, rules/clauses, rollouts), variations, settings (archive/delete), history with JSON diff, segments, SDK keys, audit log, debugger. 14 vitest + 4 Playwright e2e (real server + live TS SDK client) pass.
- Dockerfile web stage (image serves dashboard), CI `web` job, screenshots in `docs/`.
- Fixed a real race found by CI: two replicas seeding at once -> `store.WithStartupLock` (Postgres advisory lock) around bootstrap/seed.

Next steps (run 2 / run 3):
1. Dashboard: live refresh via SSE-backed admin events (now polls every 10s), environment creation UI, flag list sort/pagination, rule "duplicate" button, keyboard a11y pass.
2. Server: rate limiting for SDK endpoints, request IDs in logs, `/sdk/v1/stream` metrics per env, per-flag "last evaluated" insights (optional).
3. SDKs: Go SDK bootstrap file/cache like TS; publishable `sdk/ts` package README; React hook (`useFlag`) helper.
4. Final polish + benchmark refresh.
