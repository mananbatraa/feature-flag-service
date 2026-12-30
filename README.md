# Feature Flag Service

A self-hosted feature flag platform: a Go + Postgres backend, Go and TypeScript SDKs that evaluate flags **locally** and receive changes **live over Server-Sent Events**, percentage rollouts by deterministic hashing, targeting rules with segments, an audit log of every change, and per-environment API keys.

[![CI](https://github.com/mananbatraa/feature-flag-service/actions/workflows/ci.yml/badge.svg)](https://github.com/mananbatraa/feature-flag-service/actions/workflows/ci.yml)

- **Flags** of four kinds (boolean, string, number, JSON) with any number of variations, configured separately per environment (development, staging, production, ...).
- **Targeting**: individual context keys, ordered rules of AND-ed clauses with 14 operators (`in`, `startsWith`, `endsWith`, `contains`, `matches`, numeric comparisons, `before`/`after`, semantic-version comparisons, `segmentMatch`), prerequisites on other flags, and a default ("fallthrough") rule.
- **Percentage rollouts** at 0.001% granularity that are deterministic and sticky: the same context always lands in the same bucket, and raising a rollout from 10% to 25% keeps the original 10%.
- **Segments**: reusable groups (included keys, excluded keys, attribute rules, optional percentage).
- **Live SDKs**: the server streams a full ruleset and then per-flag patches; SDKs evaluate in-process (about 170 ns per call in Go) and keep working from the last ruleset if the server is unreachable.
- **Scheduled changes**: turn a flag on or off, or move its rollout, at a set time. Queue several to run a progressive rollout (10% on Monday, 50% on Wednesday, everyone on Friday). Each change is applied exactly once, whichever replica gets to it.
- **Usage insights**: SDKs report how often each flag was evaluated and what it served (counts only, never user data), so the dashboard can chart it and point out flags that are safe to remove: no longer evaluated, or serving everyone the same value.
- **Audit log**: who changed what, when, with an optional comment and the full before/after state.
- **Safety**: optimistic concurrency (a stale edit gets `409`, never a silent overwrite), strict validation with field-level errors, prerequisite cycle detection, and refusal to delete segments or flags that are still referenced.
- **Ops**: Prometheus metrics (stream counts per environment), per-SDK-key rate limiting, request IDs in every log line, health/readiness probes, JSON logs, graceful shutdown, a distroless image, and a two-replica docker-compose setup.

## Dashboard

React + TypeScript (Vite) app served by the server itself: a sortable flag list with per-environment toggles, a targeting editor (prerequisites, individual targets, ordered and duplicable rules, percentage rollouts with a live split bar, `Ctrl/⌘+S` to save, a warning before a reload discards edits), a schedule per flag (with the next change shown on the list), segments, SDK keys (secret shown once), an audit log with a before/after diff of every change, a usage chart per flag with a "Removal candidates" filter on the list (and a warning before you archive a flag that code still asks for), and a debugger that evaluates every flag for a JSON context and explains why. It updates **live**: an admin event stream (`GET /api/v1/events`) tells every open dashboard what changed, so a teammate's toggle appears within milliseconds (the editor warns you if someone saves a flag you are editing), falling back to polling if the stream is unavailable.

| Flags | Targeting editor |
| --- | --- |
| ![Flag list](docs/flags.png) | ![Targeting editor](docs/targeting.png) |
| **Usage** (demo data) | **Audit diff** |
| ![Usage chart](docs/usage.png) | ![Audit diff](docs/history.png) |
| **Scheduled rollout** | |
| ![Schedule tab](docs/schedule.png) | |

```bash
cd web && npm ci && npm run dev   # proxies /api to localhost:8080
```

## Architecture

```mermaid
flowchart LR
  subgraph Clients
    DASH[Dashboard / admin API users]
    GOAPP[Go service + Go SDK]
    WEBAPP[Browser or Node app + TS SDK]
  end

  subgraph Server["ffserver (any number of replicas)"]
    API[HTTP API<br/>admin + SDK + /metrics]
    SVC[Service layer<br/>validation, versions, audit]
    USE[Usage recorder<br/>sums reports in memory]
    SCH[Scheduler<br/>applies due changes]
    HUB[Stream hub<br/>per-env ruleset cache<br/>SSE fan-out]
  end

  PG[(Postgres<br/>flags, configs, segments,<br/>api_keys, audit_log,<br/>flag_usage,<br/>scheduled_changes)]

  DASH -- "Bearer admin token" --> API
  GOAPP -- "GET /sdk/v1/stream (SSE)" --> API
  WEBAPP -- "GET /sdk/v1/stream (SSE)" --> API
  API --> SVC --> PG
  SCH -- "every second" --> SVC
  PG -- "LISTEN/NOTIFY<br/>(sent inside the write tx)" --> HUB
  HUB --> API
  GOAPP & WEBAPP -. "POST /sdk/v1/usage<br/>counts, once a minute" .-> API
  API --> USE -- "hourly rollup,<br/>every 10s" --> PG
  API -. "GET /api/v1/events (SSE): what changed" .-> DASH
```

A write goes through the service layer in one transaction: it bumps the environment's version, validates the new state, writes it, appends an audit entry, and calls `pg_notify`. Postgres delivers the notification only if the transaction commits, to **every** replica that listens, so an SDK connected to replica B sees a change made on replica A. Each replica's hub applies the change to its cached ruleset and pushes a `patch` event to that environment's streams.

```mermaid
sequenceDiagram
  participant Admin
  participant A as Replica A
  participant PG as Postgres
  participant B as Replica B
  participant SDK as SDK (connected to B)
  SDK->>B: GET /sdk/v1/stream
  B-->>SDK: event: put (full ruleset, version 41)
  Admin->>A: POST /flags/checkout/environments/prod/toggle
  A->>PG: BEGIN; bump env version → 42; update config; insert audit; pg_notify; COMMIT
  PG-->>A: NOTIFY {env: prod, flag: checkout, version: 42}
  PG-->>B: NOTIFY {env: prod, flag: checkout, version: 42}
  B->>PG: load flag "checkout"
  B-->>SDK: event: patch {kind: flag, key: checkout, version: 42, data: {...}}
  Note over SDK: applied only if 42 > the flag's current version
```

### Repository layout

| Path | What |
| --- | --- |
| `eval/` | Data model and the evaluation engine (pure Go, no I/O), validation, hashing. Shared by the server and the Go SDK. |
| `internal/store/` | `Store` interface with Postgres (pgx, embedded migrations, LISTEN/NOTIFY) and in-memory implementations; `storetest/` is the contract suite both pass. |
| `internal/service/` | Domain operations: versions, validation, references, audit, change notifications. |
| `internal/stream/` | Per-environment ruleset cache and SSE fan-out. |
| `internal/scheduler/` | The loop that runs due scheduled changes. |
| `internal/usage/` | Buffers reported evaluation counts and flushes them as hourly rollups; retention. |
| `internal/api/` | HTTP handlers, auth, CORS, metrics middleware, static dashboard hosting. |
| `sdk/go/ffclient/` | Go SDK. |
| `sdk/ts/` | TypeScript SDK (`@ffs/sdk`), works in Node 18+ and browsers. |
| `web/` | Dashboard (React 19, React Router, TanStack Query), vitest + Playwright tests. |
| `testdata/` | Evaluation test vectors shared by the Go engine and the TypeScript SDK. |
| `cmd/ffserver`, `cmd/ffbench` | The server, and the update-propagation benchmark. |

## Running it

### Docker Compose (Postgres + two replicas)

```bash
docker compose up --build
# replica 1: http://localhost:8080   replica 2: http://localhost:8081
# admin token: dev-admin-token-change-me (override with FFS_ADMIN_TOKENS)
```

`FFS_SEED_DEMO=true` (set in the compose file) creates three example flags and a "Beta testers" segment, and logs an SDK key for the development environment.

### Locally

```bash
go run ./cmd/ffserver   # needs FFS_ADMIN_TOKENS; without DATABASE_URL it uses the in-memory store
FFS_ADMIN_TOKENS=me:dev-admin-token-change-me FFS_SEED_DEMO=true go run ./cmd/ffserver
```

### Configuration

| Variable | Default | Meaning |
| --- | --- | --- |
| `FFS_ADMIN_TOKENS` | (required) | `name:token,name2:token2`. The name is recorded as the actor in the audit log. Tokens must be at least 16 characters. |
| `DATABASE_URL` | (in-memory) | Postgres URL. Migrations run on start under an advisory lock. |
| `FFS_ADDR` | `:8080` | Listen address. |
| `FFS_BOOTSTRAP_ENVS` | `development,staging,production` | Environments created on first start. |
| `FFS_SEED_DEMO` | `false` | Create demo flags on an empty database. |
| `FFS_STATIC_DIR` | | Serve a built dashboard from this directory. |
| `FFS_CORS_ORIGINS` | | Origins allowed to call the admin API from a browser (SDK endpoints allow any origin). |
| `FFS_SSE_HEARTBEAT` | `15s` | Keep-alive comment interval on SDK streams. |
| `FFS_SSE_BUFFER` | `256` | Per-stream queue; a client that falls this far behind is disconnected and gets a fresh ruleset when it reconnects. |
| `FFS_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error`. |
| `FFS_SHUTDOWN_TIMEOUT` | `10s` | Graceful shutdown limit. |
| `FFS_SDK_RATE_LIMIT` | `50` | Requests per second per SDK key on `/sdk/v1/*` (token bucket; `0` disables). Over the limit: `429` with `Retry-After`, which both SDKs respect. |
| `FFS_SDK_RATE_BURST` | `100` | Bucket size: how many requests a key may make at once (e.g. a fleet reconnecting after a deploy). Usage reports have a separate bucket of the same size. |
| `FFS_SCHEDULE_INTERVAL` | `1s` | How often each replica looks for scheduled changes that are due, so also how late one may be. |
| `FFS_USAGE_FLUSH_INTERVAL` | `10s` | How often buffered usage counts are written to the database. |
| `FFS_USAGE_RETENTION` | `2160h` | How long hourly usage is kept (at least 744h). The newest hour of every flag is kept forever, so "last evaluated" survives. |

## Using the SDKs

Create an SDK key for an environment (`POST /api/v1/environments/{env}/keys`); the secret is shown once and stored only as a SHA-256 hash.

**Go**

```go
client := ffclient.New(ffclient.Config{BaseURL: "http://localhost:8080", SDKKey: os.Getenv("FF_SDK_KEY")})
defer client.Close()
_ = client.WaitForInitialization(ctx) // until then every call returns the default

user := ffclient.User("user-42", "plan", "pro", "country", "IN")
if client.Bool("new-checkout", user, false) { ... }
limit := client.Float64("rate-limit", user, 100)
detail := client.Detail("new-checkout", user) // value, variation index, reason (RULE_MATCH, ruleId, inRollout, ...)
client.OnChange(func(ev ffclient.ChangeEvent) { log.Println("flag changed:", ev.Key) })
```

Set `CacheFile: "/var/cache/myapp/flags.json"` to keep the last ruleset on disk: a process that restarts while the flag server is down then serves the real rules (`client.FromCache()` reports it) instead of code defaults. Writes are atomic and coalesced, and a cache written for a different SDK key is ignored. `ffclient.NewFromFile(path)` builds an offline client from a cache file or a saved `/sdk/v1/ruleset` response, which is handy in tests.

**TypeScript**

```ts
import { createClient } from "@ffs/sdk";

const flags = createClient({
  baseUrl: "https://flags.example.com",
  sdkKey: process.env.FF_SDK_KEY!,
  cache: { get: () => localStorage.getItem("ff"), set: (v) => localStorage.setItem("ff", v) }, // optional: instant start
});
await flags.waitForInitialization(2000).catch(() => {}); // serve defaults on timeout

const user = { key: "user-42", attributes: { plan: "pro", appVersion: "2.4.1" } };
if (flags.boolVariation("new-checkout", user, false)) { ... }
flags.onChange((ev) => rerender());
```

**React** (`@ffs/sdk/react`, React 18+ as an optional peer dependency): components re-render when a flag they read changes.

```tsx
import { FlagProvider, useFlag } from "@ffs/sdk/react";

<FlagProvider client={flags} context={{ key: user.id, attributes: { plan: user.plan } }}>
  <App />
</FlagProvider>;

function Checkout() {
  const newFlow = useFlag("new-checkout", false); // always a boolean: the default if the flag is missing or not a boolean
  return newFlow ? <NewCheckout /> : <OldCheckout />;
}
```

**Usage reports.** Both SDKs count evaluations and report the totals about once a minute, and once more on `Close()` / `close()` (in a browser, also when the page is hidden). A report contains flag keys, variation indexes and counts, never contexts. Change the interval with `UsageInterval` / `usageIntervalMs`, or turn reports off with `DisableUsage` / `disableUsage`. Tag a flag `permanent` (kill switches, operational limits) to keep it out of the removal candidates.

The TypeScript SDK reads the stream with `fetch` rather than `EventSource`, so it can send the key in an `Authorization` header and runs unchanged in Node and browsers. SDK keys give read access to an environment's full ruleset, so in a browser use a key for an environment whose rules you are comfortable exposing, or evaluate on your server with `POST /sdk/v1/evaluate`.

## API overview

Admin endpoints take `Authorization: Bearer <admin token>`; SDK endpoints take the SDK key. Every response carries an `X-Request-ID` (yours, if you send a sane one), which is also logged with the request.

| Method and path | Purpose |
| --- | --- |
| `GET/POST /api/v1/environments` | List / create environments |
| `GET/POST /api/v1/flags`, `GET/PATCH/DELETE /api/v1/flags/{key}` | Flags (`?archived=true` lists archived ones; delete requires archiving first) |
| `POST /api/v1/flags/{key}/archive`, `/restore` | Archive or restore |
| `PUT /api/v1/flags/{key}/environments/{env}` | Replace targeting; body includes the `version` you read (`409 stale` otherwise) |
| `POST /api/v1/flags/{key}/environments/{env}/toggle` | Turn on/off without touching targeting |
| `POST /api/v1/flags/{key}/environments/{env}/schedule` | Schedule a change: `{"runAt": "2027-01-04T09:00:00Z", "enabled": true, "fallthrough": {...}, "comment": "10%"}`, with `enabled`, `fallthrough` or both |
| `GET /api/v1/flags/{key}/schedule`, `DELETE .../{id}` | Pending changes in running order and the latest finished ones / cancel a pending one |
| `GET /api/v1/environments/{env}/schedule` | Everything pending in an environment |
| `GET/POST /api/v1/environments/{env}/segments`, `GET/PUT/DELETE .../{key}` | Segments |
| `GET/POST /api/v1/environments/{env}/keys`, `DELETE .../{id}` | SDK keys (revoking closes open streams) |
| `POST /api/v1/environments/{env}/evaluate` | Debug: evaluate flags for a context with reasons |
| `GET /api/v1/environments/{env}/usage?days=7` | Evaluations, last evaluation and status of every flag (`active`, `launched`, `inactive`, `new`, `unknown`) |
| `GET /api/v1/flags/{key}/usage?days=7` | One flag in every environment, with a series per hour (`days=1`) or per UTC day (up to 30) |
| `GET /api/v1/audit?resourceType=&resourceKey=&env=&actor=&before=&limit=` | Audit log, newest first, cursor paging |
| `GET /api/v1/events` | SSE for dashboards: `ready`, then a `change` (`{env, kind, key, envVersion}`) for every committed flag, segment, key or schedule change in any environment |
| `GET /sdk/v1/ruleset` | Full ruleset (`ETag`/`If-None-Match` supported) |
| `GET /sdk/v1/stream` | SSE: `put`, then `patch` / `delete`, heartbeats every 15s |
| `POST /sdk/v1/evaluate` | Server-side evaluation for thin clients |
| `POST /sdk/v1/usage` | Report evaluation counts: `{"counts": [{"flag": "checkout", "variation": 0, "count": 120}]}` (`null` variation: the caller's default was used). Answers `202` |
| `GET /healthz`, `/readyz`, `/metrics` | Probes and Prometheus metrics |

Validation errors come back as `422` with field paths, for example `{"field": "rules[0].serve.rollout", "message": "weights must sum to 100000 (100%), got 90000"}`.

## Design decisions

**Evaluation runs in the SDK, not on the server.** A flag check sits on hot paths (every request, every render), so it must not cost a network round trip or fail when the flag service is down. SDKs hold the whole environment ruleset (usually a few KB) and evaluate locally; the server only distributes changes.

**One hashing algorithm, two implementations, one set of test vectors.** Rollouts must put a user in the same bucket whether the Go backend or the TypeScript frontend evaluates the flag. The bucket is `murmur3_32("<flag key>.<salt>.<context value>") mod 100000`: MurmurHash3 is fast, well distributed and easy to port exactly (the TS version uses `Math.imul`). `testdata/eval-vectors.json` (34 hand-written cases covering every operator, reason and edge case) and `testdata/bucket-vectors.json` (generated buckets, including Unicode keys) are run by both test suites, and CI additionally compares 200 SDK evaluations against the server's own evaluate endpoint.

**Sticky, independent rollouts.** Each flag gets a random salt per environment, so two 50% rollouts are independent (about 25% of users get both, which a test checks) instead of always hitting the same half. Rollout slices grow from the start of the hash space, so increasing a percentage only adds users.

**A single version counter per environment.** Every write bumps the environment's version, and the changed item takes that number as its version. That gives a total order for SDK updates: a patch is applied only if it is newer than the item the SDK holds, so duplicated, re-ordered or replayed events (reconnects, several replicas) can never roll a flag back. The same version doubles as the optimistic-concurrency token for edits, and as the ruleset `ETag`.

**Postgres LISTEN/NOTIFY instead of a message broker.** Notifications are sent inside the writing transaction, so they are delivered exactly when (and only if) the change commits, with no dual-write problem and no extra infrastructure. If a replica's listener reconnects it may have missed notifications, so it reloads every ruleset and sends a fresh `put` to its streams. If the hub's queue overflows it does the same rather than dropping a change.

**SSE rather than WebSockets.** Updates flow one way; SSE is plain HTTP (works through proxies and load balancers, `X-Accel-Buffering: no` for nginx), and reconnecting clients simply receive a fresh `put`. The server disconnects a stream that falls 256 events behind instead of buffering without limit.

**Copy-on-write rulesets.** Both the server hub and the SDKs replace the ruleset pointer on every change instead of mutating it, so evaluations never take a lock and never see a half-applied update.

**Evaluation never throws.** Unknown flags, malformed configs, prerequisite cycles, type mismatches and an uninitialized client all produce the caller's default plus an `ERROR` reason, which `Detail` / `variationDetail` expose for debugging.

**Usage is counted in the SDK and rolled up twice.** Evaluation is local, so the server cannot see it, and an event per evaluation would cost more than the evaluation. The SDK keeps one counter per flag and variation (a map lookup and an atomic add) and the server sums the reports of all clients in memory before writing hourly rows, so database writes grow with the number of flags in use, not with traffic or clients. The price is precision at the edges: a server crash loses up to one flush interval, and a report whose response is lost is sent again and counted twice. That is the right way round for this job, because over-counting never makes a flag that is in use look unused.

**A flag is only called removable on evidence.** `inactive` requires that the environment's SDKs have been reporting for the whole window; before that the status is `unknown`, not a false alarm. `launched` requires both that every evaluation served one variation and that the targeting, unchanged for the whole window, can serve no other (a 99.999% rollout does not qualify). Prerequisites of other flags and flags tagged `permanent` are never suggested. Archived flags are still counted: they show which code would notice a delete.

**A scheduled change is a small edit, not a saved copy of the targeting.** It holds only what it sets (on/off, the default rule) and is applied to the targeting as it is at that moment, so a rule added between scheduling and running is not undone. It is validated twice, when scheduled and when it runs; one that no longer applies (the flag was archived) is marked `failed` with the reason instead of being retried forever.

**Every replica runs the scheduler, and there is no leader.** The transaction that edits the flag also moves the change from `pending` to `applied`, under the lock that already serialises writers of an environment. Whichever replica gets there second finds nothing pending, and a crash halfway leaves the change pending, so it is neither lost nor made twice. Changes that came due while every server was down run at the next start, in order. If one cannot be stored, later changes to the same flag and environment wait for it, because a late retry would otherwise undo them.

**Strict input.** The admin API rejects unknown JSON fields (`"clauses"` misspelled must not silently disable a rule), validates every operator's values (regexes compile, semvers parse, weights sum to 100%), checks that prerequisites and segments exist, and refuses edits that would create prerequisite cycles.

## Benchmarks

Measured on a 4-vCPU sandbox (server, Postgres and all clients on the same machine).

**Update propagation** (`cmd/ffbench`: 1,000 Go SDK clients, each on its own SSE stream; 30 flag toggles; time from sending the admin request until a client's `OnChange` sees the new value):

| Setup | p50 | p95 | p99 | all 1,000 clients updated (p50 / max) |
| --- | --- | --- | --- | --- |
| 1 replica, in-memory store | 6.5 ms | 10.4 ms | 17.8 ms | 9.7 / 19.1 ms |
| 1 replica, Postgres | 9.0 ms | 13.3 ms | 19.2 ms | 12.5 / 21.1 ms |
| 2 replicas, Postgres: write to A, clients on B | 8.2 ms | 11.9 ms | 16.1 ms | 11.6 / 17.9 ms |

```bash
go run ./cmd/ffbench -url http://localhost:8081 -admin-url http://localhost:8080 -token "$TOKEN" -clients 1000   # 50 clients per SDK key by default
```

**Evaluation cost** (`go test -bench`):

| Benchmark | Time | Allocations |
| --- | --- | --- |
| `eval.Evaluate`, flag with 20 two-clause rules + 50/50 rollout | 421 ns | 1 |
| `eval.Bucket` (hash one context) | 32 ns | 0 |
| `ffclient.Client.Bool` (rule + rollout, parallel) | 174 ns | 3 |

**Cost of counting usage** (Go 1.27, median of 5 runs, 4 goroutines all hitting the same flag, which is the worst case for a shared counter): `Client.Bool` goes from 67 ns to 125 ns, with no extra allocations.

**Usage storage** (Postgres 16): 200 flags with two variations, evaluated every hour for 90 days, are 864,400 rows (155 MB with indexes). The query behind an environment's report takes about 50 ms on that table; pruning an hour of it takes about 5 ms.

## Testing

```bash
go test -race ./...                                   # in-memory store
FFS_TEST_DATABASE_URL=postgres://... go test -race -p 1 ./...   # also runs every store and service test on Postgres
go test ./eval -run '^$' -fuzz FuzzEvaluate -fuzztime 30s
cd sdk/ts && npm ci && npm test
cd web && npm ci && npm test && npm run build && (cd .. && go build -o bin/ffserver ./cmd/ffserver) && npx playwright test
```

- `eval`: shared vectors, distribution and stickiness of rollouts, salt independence, semver precedence, validation field paths, and a fuzz test (arbitrary flag, segment and context JSON must never panic or return an out-of-range variation).
- `internal/store/storetest`: one contract suite (CRUD, conflicts, optimistic versions, cascades, audit paging, rollback, ordered change feed) run against both stores.
- `internal/service`: domain rules against both stores (concurrency, references, cycles, audit, key revocation, change publication), and scheduled changes: four servers racing over 20 due changes make each one once and in order, a lost connection never reorders them, a failed one leaves nothing behind.
- `internal/api`: HTTP end to end, including SSE `put`/`patch`/`delete`, key revocation closing streams, the admin event stream, per-key rate limiting (`429` + `Retry-After`), request IDs, ETags, CORS and metrics.
- `internal/usage`: hourly rollup, unknown flags, no counts lost or doubled while the store is down (concurrent, exact), final flush, retention.
- `internal/scheduler`: runs at once on start, survives errors, stops with its context.
- `internal/ratelimit`: token-bucket refill and burst, per-key isolation, idle-bucket sweeping, and an exact-count concurrency test.
- `sdk/go`, `sdk/ts`: live updates, reconnects, idle-stream watchdog, stale-patch rejection, typed variations, bootstrap/cache, the Go cache file surviving a server outage (and ignoring caches for other keys or corrupt ones), `Retry-After`, the React hooks re-rendering on live patches, usage reports (exact counts across concurrent evaluations, retries, a close during a report), and a live-server parity test.
- `web`: vitest + Testing Library against a fake API (login, toggles, flag creation, column sorting, rule duplication and keyboard save, exact PUT bodies, client-side and server validation, stale-edit conflicts), and Playwright end-to-end tests against the real server: a targeting change made in the dashboard reaches a live TypeScript SDK client in milliseconds and shows up in the audit diff; two tabs editing the same flag get a warning and a conflict instead of a silent overwrite; a toggle in one browser appears in another in under 3 seconds without a reload (live events, not polling); creating an environment; duplicating a rule and saving with the keyboard persists both rules; evaluations made by an SDK client appear on the usage tab; a scheduled change is applied on time and shown without a reload.
- CI also builds the Docker image and runs `scripts/compose-smoke.sh`: a toggle made on replica 1 must reach an SSE client on replica 2, and a scheduled change must be applied exactly once.

## Roadmap

See [PROGRESS.md](PROGRESS.md).
