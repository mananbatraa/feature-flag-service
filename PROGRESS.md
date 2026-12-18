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

Test status: Go 118 test cases (incl. subtests; Postgres variants need FFS_TEST_DATABASE_URL) all pass with -race; golangci-lint 0 issues; TS SDK 61 vitest pass (+1 live-server integration, passes locally).

Next steps (run 2 / run 3):
1. `web/`: React + TypeScript (Vite) dashboard: login with admin token, env switcher, flag list with per-env toggles, flag detail (variations, targeting editor: targets, rules/clauses, rollout sliders, prerequisites), segments, SDK keys (show secret once), audit log with before/after diff, evaluate debugger. vitest + Testing Library.
2. Serve the dashboard from ffserver (`FFS_STATIC_DIR`), add a web build stage to the Dockerfile, CI job for web (lint, typecheck, vitest, build).
3. Playwright e2e (pin @playwright/test 1.63.0 to match the sandbox Chromium): create flag, edit targeting, see live update through the TS SDK on a test page, audit entry visible.
4. Screenshot of the dashboard in README.
