# Chirypto

Chirypto is a serious learning and demo project for read-only cryptocurrency market research, initially aimed at people learning about markets. It is **not a production application**; the goal is to practice thoughtful engineering without adding operational complexity just for its own sake.

## Direction

- **Backend/API first.** The first usable work should establish a small, well-tested API slice.
- **Web later, in parallel.** Begin the web client when roughly 60% of the planned API scope is implemented and its core contracts are stable enough to build against. Continue backend work alongside it; this is a planning checkpoint, not a precise metric or a requirement to finish the backend.
- **Mobile much later.** Android and iOS are deferred until the backend and API have matured further.
- **Evaluate providers before choosing one.** Review coverage, freshness, quotas, cost, attribution, caching, retention, and redistribution rights before integrating provider data.
- **Keep the product read-only.** No wallets, private keys, exchange trading credentials, order placement, trading, custody, deposits, withdrawals, or funds transfers.

The longer-term product may expand with exchange comparisons, watchlists, alerts, and source/freshness-aware quote updates. Market overview, asset catalog, latest quote, daily history, and mover reads are implemented in the Phase 8 API.

## Planned backend direction

The design documents describe a Go monorepo with a versioned public REST API (`/api/v1`) and distinct responsibilities for Public API, Market Data, Realtime Gateway, and Alert Worker. The proposed supporting technologies include PostgreSQL, Redis, NATS JetStream, gRPC/Protocol Buffers, and OpenAPI. This is a target architecture to approach in bounded milestones—not a requirement to build every component before delivering useful API behavior. The initial CoinLore provider choice is recorded in the provider matrix; broader audience and distribution rights remain subject to review.

## Current status

Phases 2–11 established local infrastructure, contracts, authentication, canonical market data, watchlists/preferences, and alert APIs; see the roadmap and linked architecture documents for details. The Phase 12 web client now uses the versioned Public API for the public market overview and user-scoped account journeys, and the Realtime Gateway for authenticated synthetic quote subscriptions. Local market display uses only the `demo.seed.v1` fixture; provider-backed display remains disabled in production pending terms review. This is not production readiness: email verification, password recovery/MFA, alert delivery from the synthetic seed, audit retention/review, provider-rights review, and deployment/security review remain deferred.

## Running locally

Install the tools described in [CONTRIBUTING.md](CONTRIBUTING.md). Copy `.env.example` to `.env` and replace each placeholder with a unique, URL-safe local value, then run `task infra:validate`, `task infra:up`, and `task infra:check` from the repository root. The startup command waits for PostgreSQL, Redis, and NATS health checks; the check command verifies authentication and database isolation. For the containerized backend, use the commands below; deployment and production checks remain out of scope.

### Containerized backend

With local `.env` values set, build and start the four backend services with their service-scoped migration jobs:

```powershell
task backend:build
task backend:up
task backend:e2e
task backend:status
```

`backend:up` waits for PostgreSQL, Redis, and NATS, provisions the local `CHIRYPTO_EVENTS` stream with the operator identity, applies each database's migrations through a one-shot container, then waits for backend readiness. `backend:e2e` starts the stack if needed, loads the synthetic SQL fixture, and runs its smoke test from a minimal test container on the Compose network; it checks both service readiness and the seeded BTC asset/USD quote through the Public API and Market Data gRPC service. Market Data polling is disabled for this deterministic local scenario. Only the Public API (`127.0.0.1:8080`) and Realtime Gateway (`127.0.0.1:8082`) are published to loopback; Market Data, Alert Worker, and all service-to-service traffic stay on the Compose network. Override those host ports with `CHIRYPTO_API_HOST_PORT` and `CHIRYPTO_REALTIME_HOST_PORT` in `.env`. Use `task backend:migrate` to run migrations separately, `task backend:down` to stop only backend containers, and `task infra:down` to stop the complete Compose stack without deleting volumes.

Compose health-gates initial startup; restarting PostgreSQL, Redis, or NATS does not restart dependent app containers. Readiness may be temporarily unavailable while clients reconnect, while liveness remains process-focused; the local recovery check confirmed all four services became ready again without app restarts, and PostgreSQL migration state, a Redis value, and a JetStream message persisted across the dependency restarts. An unhealthy status alone does not trigger a container restart. Inspect `task backend:status` and service logs if readiness does not recover; `task infra:down` preserves named data volumes, while `docker compose down --volumes` deletes them.

### Web market demo

The Phase 12 React/TypeScript app reads market data through the local Public API and supports browser sessions, watchlists, preferences, alert rules, authenticated Realtime Gateway subscriptions, and a browser connectivity notice when offline. It accepts only the local `demo.seed.v1` provider; all prices remain synthetic, not current market data. The seeded SQL fixture does not publish market events, so the local WebSocket may connect without receiving quote updates and alert rules will have no trigger events or delivery. With Node.js `22.13+` (22.x) or `24+` and npm installed, configure the local origin allowlist in `.env`:

```text
CHIRYPTO_BROWSER_ALLOWED_ORIGINS=http://127.0.0.1:5173,http://127.0.0.1:4173
```

For a host-run backend, start Compose dependencies, apply migrations, and seed the Market Data database:

```powershell
task infra:up
task db:migrate
task db:market:seed-demo
```

In separate terminals from the repository root, start `task marketdata:run`, `task app:run`, `task realtime:run`, and `task alertworker:run`. The web app's Vite proxy targets API `127.0.0.1:8080` and Realtime `127.0.0.1:8082` by default; override them with `VITE_API_PROXY_TARGET` and `VITE_REALTIME_PROXY_TARGET` if your local addresses differ. Development/test market display is enabled by default; production remains opt-in after provider-terms review.

```powershell
cd web
npm ci
npm run dev
```

Open the printed Vite URL (normally `http://127.0.0.1:5173/`). Run `npm run check` in `web` for formatting, lint, unit tests, TypeScript, and a production build. For browser journey tests, run `npx playwright install chromium` once, then `npm run test:e2e`; most E2E tests use contract-shaped synthetic API and WebSocket responses and do not require the backend. The live Public API tests skip when the API is unavailable. Vite dev and preview responses include security headers; production hosting must apply an equivalent CSP and security-header policy. Browser access tokens remain in memory; the only stored refresh-operation value is a non-secret UUID idempotency key, not an access or refresh credential.

To run the real browser-session acceptance test, include both `http://127.0.0.1:5173` and `http://127.0.0.1:4173` in `CHIRYPTO_BROWSER_ALLOWED_ORIGINS` and restart the Public API. Create a dedicated local test account (do not use a personal or production account), then from `web` set `CHIRYPTO_E2E_EMAIL` and `CHIRYPTO_E2E_PASSWORD` in the current PowerShell session and run `npm run test:e2e -- '--grep=completes browser session refresh and logout against the real API'`. The test verifies the real cookie refresh, account reads, credential-storage boundary, logout, and rejection of invalid CSRF and untrusted Origins; it does not register or leave behind additional accounts. Clear those environment variables when finished.

To verify alert-rule persistence against the real API, first follow the complete local backend setup above, including the synthetic Market Data seed, and use the same dedicated local test account. From `web`, run `npm run test:e2e -- '--grep=creates, updates, and deletes an alert rule against the real API'`. The journey creates a uniquely identified temporary rule, updates it, and deletes it (with cleanup after test failures); the synthetic fixture does not emit trigger events, so it does not test alert evaluation or notification delivery. Clear the account environment variables when finished.

To verify a real browser realtime subscription and recovery, include `http://127.0.0.1:4173` in the same `CHIRYPTO_BROWSER_ALLOWED_ORIGINS` value for both the Public API and Realtime Gateway, then start the Public API, Market Data, and Realtime Gateway with the seeded local synthetic market data. Set the dedicated test-account variables and run `npm run test:e2e -- '--grep=subscribes to synthetic quotes through the live browser gateway'` from `web`. The Chromium journey verifies ticket issuance, bounded subscription acknowledgement, then closes the actual browser socket with a retryable code and confirms the REST snapshot succeeds before a fresh ticket and subscription. If the Gateway uses a non-default URL, set `VITE_REALTIME_PROXY_TARGET` to that base URL; the test uses it for both browser proxying and readiness checks. The synthetic fixture does not publish quote events, so the test does not expect live quote updates. Clear the account and proxy environment variables when finished.

`task infra:acceptance` verifies repeatable clean initialization and restart recovery in a separate Compose project; it temporarily stops and then restores the normal stack if it was running, without deleting its volumes. Run the services with `task app:run`, `task marketdata:run`, `task realtime:run`, or `task alertworker:run`; these commands load `.env` and expose health endpoints (Market Data also exposes gRPC health on port `9090`). Configured dependencies must be healthy during startup. Use `task infra:status`, `task infra:logs`, and `task infra:down` to inspect, troubleshoot, and stop local dependencies. `task infra:down` preserves data. To intentionally delete all local database, cache, and JetStream data, run `docker compose down --volumes --remove-orphans`.

For the Phase 6 synthetic market-data fixture, start `task marketdata:run` with `CHIRYPTO_ENVIRONMENT=development` (the default when unset). In Postman send `GET http://127.0.0.1:8081/dev/marketdata/fixtures`, or run:

```powershell
curl.exe --include http://127.0.0.1:8081/dev/marketdata/fixtures
```

The response is deterministic synthetic data, not a live quote. This route is not registered outside the development environment.

For the versioned market read API, load synthetic records into the local Market Data database after migrations:

```powershell
task db:migrate:market
task db:market:seed-demo
```

The seed is repeatable and creates three clearly named sample assets, fresh USD quotes, and 31 complete daily candles per asset for testing history and movers. It uses the synthetic `demo.seed.v1` source and is for local development only; never run it against production or present its values as real market data. It does not create outbox events. The database is managed by Market Data, so the seed runs there rather than through the Public API.

Market Data runs bounded retention passes on startup and daily when its database is configured: candle rows are kept for 365 days and successfully published outbox rows for 30 days. Unpublished outbox records and candle backfill cursors are not removed; see [ADR 0014](docs/decisions/0014-market-data-retention.md). Operational metrics are available at `GET /metrics` on a separate listener (`127.0.0.1:9091` by default); production requires an explicit private-network `CHIRYPTO_MARKETDATA_METRICS_ADDR`. See the [Market Data dashboard and scrape notes](docs/observability/README.md).

Live Market Data polling is disabled by default. To enable the private/local CoinLore collector, set `CHIRYPTO_MARKETDATA_POLL_ENABLED=true` and optionally `CHIRYPTO_MARKETDATA_POLL_INTERVAL=5m` (minimum `1s`, maximum `24h`); a migrated Market Data database must be configured. Instances use a PostgreSQL advisory lock so only one polls at a time, and CoinLore provider IDs are recorded for review before quotes or candles are ingested. Daily candles use a bounded recent-history backfill and UTC gap cursor; candle events are not published yet. Do not enable broader display or redistribution until provider terms have been reviewed.

The initial PostgreSQL bootstrap creates separate `app_db`, `market_db`, and `alert_db` databases and service roles on the first initialization of its data volume, and prevents each role from connecting to another service's database. `task db:migrate` runs the pinned Goose CLI against each service database; the Market Data migrations create canonical assets, provider-to-canonical mapping review records, latest quote snapshots, a transactional quote outbox, daily candle observations, and backfill cursors in `market_db`. Candle rows are not yet published as events. See [authentication setup](docs/authentication.md) for routes and signing/derivation key configuration. Development/test may use ephemeral auth keys when none are configured; production must use secret-managed keys. To re-run the first-start bootstrap after changing credentials, remove the local volumes only with the destructive command above.

Run `task contracts:check` to lint the OpenAPI and Protobuf contracts, verify that repeated descriptor generation is byte-for-byte identical, and run JSON-schema sanity tests. Run `task db:contracts:check` to generate SQLC code when `sqlc.yaml` exists and validate available Goose migrations. The contract check requires Node.js `22.12+`/npm and downloads pinned CLI versions on first use. The generated `marketdata.binpb` file is ignored by Git. Market reads are implemented under `/api/v1/market`; browser refresh uses `/api/v1/auth/browser/*`, and Realtime uses the documented `/ws` protocol. Each service binary supports `--version`; `task build BUILD_VERSION=... BUILD_COMMIT=...` embeds build identifiers (defaults are `dev` and `unknown`).

## Documentation

| Document                                                           | What it covers                                                          |
| ------------------------------------------------------------------ | ----------------------------------------------------------------------- |
| [Implementation roadmap](docs/11-implementation-roadmap.md)        | Phases, milestones, deliverables, and exit criteria                     |
| [Market-data provider matrix](docs/market-data-provider-matrix.md) | Synthetic fixture details and live-provider approval checklist          |
| [ADR 0007](docs/decisions/0007-market-data-domain-and-fixture.md)  | Canonical market identity, mapping review, and fixture boundary         |
| [ADR 0008](docs/decisions/0008-coinlore-private-local-adapter.md)  | CoinLore provider contract and private/local-use limits                 |
| [ADR 0010](docs/decisions/0010-marketdata-poll-leadership.md)      | Opt-in scheduled collection and PostgreSQL poll leadership              |
| [ADR 0013](docs/decisions/0013-market-candle-backfill.md)          | Daily candle persistence and UTC gap backfill policy                    |
| [ADR 0014](docs/decisions/0014-market-data-retention.md)           | Candle and published outbox retention policy                            |
| [ADR 0015](docs/decisions/0015-market-data-observability.md)       | Market Data metrics endpoint and dashboard decision                     |
| [Market Data observability](docs/observability/README.md)          | Prometheus scraping, Grafana dashboard, and endpoint exposure guidance  |
| [System architecture](docs/02-system-architecture.md)              | Service responsibilities, communication, ownership, and resilience      |
| [Security architecture](docs/06-security-architecture.md)          | Threat model, authentication, authorization, and security controls      |
| [Authentication](docs/authentication.md)                           | Current auth endpoints, key configuration, rotation and limitations     |
| [Infrastructure](docs/08-kubernetes-and-infrastructure.md)         | Local development, containers, Kubernetes, and deployment learning path |
| [Event contracts](docs/event-contracts.md)                         | Event envelope, subjects, and delivery expectations                     |
| [WebSocket protocol](docs/websocket-protocol.md)                   | Message schemas and connection lifecycle                                |
| [Agent guidelines](AGENTS.md)                                      | Engineering, security, testing, and scope rules for coding work         |

## Data and provider caution

Market data is not automatically licensed for redistribution. Before using a provider in a client-facing experience, verify and document its current terms for attribution, display, caching, storage, historical retention, and redistribution. Keep provider credentials on the backend, and show data source and freshness so cached or delayed values are not presented as guaranteed live quotes.
