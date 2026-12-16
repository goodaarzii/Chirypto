# Chirypto

Chirypto is a serious learning and demo project for read-only cryptocurrency market research, initially aimed at people learning about markets. It is **not a production application**; the goal is to practice thoughtful engineering without adding operational complexity just for its own sake.

## Direction

- **Backend/API first.** The first usable work should establish a small, well-tested API slice.
- **Web later, in parallel.** Begin the web client when roughly 60% of the planned API scope is implemented and its core contracts are stable enough to build against. Continue backend work alongside it; this is a planning checkpoint, not a precise metric or a requirement to finish the backend.
- **Mobile much later.** Android and iOS are deferred until the backend and API have matured further.
- **Evaluate providers before choosing one.** Review coverage, freshness, quotas, cost, attribution, caching, retention, and redistribution rights before integrating provider data.
- **Keep the product read-only.** No wallets, private keys, exchange trading credentials, order placement, trading, custody, deposits, withdrawals, or funds transfers.

The longer-term product may include market overviews, asset research and historical candles, exchange comparisons, watchlists, alerts, and source/freshness-aware quote updates. These are plans, not implemented capabilities.

## Planned backend direction

The design documents describe a Go monorepo with a versioned public REST API (`/api/v1`) and distinct responsibilities for Public API, Market Data, Realtime Gateway, and Alert Worker. The proposed supporting technologies include PostgreSQL, Redis, NATS JetStream, gRPC/Protocol Buffers, and OpenAPI. This is a target architecture to approach in bounded milestones—not a requirement to build every component before delivering useful API behavior. The initial CoinLore provider choice is recorded in the provider matrix; broader audience and distribution rights remain subject to review.

## Current status

The Phase 2 local-infrastructure exit criteria have been verified on Windows with Docker Desktop. Phase 3 contracts and CI checks cover OpenAPI errors, Protobuf compatibility, event envelopes, WebSocket messages, repeatable descriptor generation, Go quality checks, vulnerability and secret scanning, and build metadata; hosted GitHub Actions still needs to pass before its exit criteria are confirmed. Phase 4 runtime foundations are implemented. Phase 5 is complete against its roadmap exit criteria: the Public API has password registration/login, short-lived EdDSA access JWTs, hash-only idempotent refresh rotation and replay revocation, logout and per-session revocation, owner-scoped profile/preferences/session endpoints, rate limits, audit events, negative ownership tests, and documented browser/mobile credential-storage and account-recovery threat models. Phase 6 is complete for private/local use: it includes canonical market models, provider mapping review state, a Market Data catalog migration/repository, a synthetic development fixture route, and a CoinLore v2 adapter limited to USD snapshots and daily OHLCV. Phase 7 now includes opt-in scheduled quote collection and candle backfill under PostgreSQL leadership; quote snapshots and candle rows are persisted, with quote outbox delivery and bounded retention of aged candles and published outbox events, while candle event publication and the other remaining Phase 7 items are tracked in the roadmap. CoinLore snapshot times are not exchange trade times, and broader display/redistribution rights have not been approved. Public market APIs remain future work. This is not production readiness: browser/mobile integrations, email verification, password recovery/MFA, audit retention/review, user-facing provider-rights review, and security/deployment review remain deferred.

## Running locally

Install the tools described in [CONTRIBUTING.md](CONTRIBUTING.md). Copy `.env.example` to `.env` and replace each placeholder with a unique, URL-safe local value, then run `task infra:validate`, `task infra:up`, and `task infra:check` from the repository root. The startup command waits for PostgreSQL, Redis, and NATS health checks; the check command verifies authentication and database isolation.

`task infra:acceptance` verifies repeatable clean initialization and restart recovery in a separate Compose project; it temporarily stops and then restores the normal stack if it was running, without deleting its volumes. Run the services with `task app:run`, `task marketdata:run`, `task realtime:run`, or `task alertworker:run`; these commands load `.env` and expose health endpoints (Market Data also exposes gRPC health on port `9090`). Configured dependencies must be healthy during startup. Use `task infra:status`, `task infra:logs`, and `task infra:down` to inspect, troubleshoot, and stop local dependencies. `task infra:down` preserves data. To intentionally delete all local database, cache, and JetStream data, run `docker compose down --volumes --remove-orphans`.

For the Phase 6 synthetic market-data fixture, start `task marketdata:run` with `CHIRYPTO_ENVIRONMENT=development` (the default when unset). In Postman send `GET http://127.0.0.1:8081/dev/marketdata/fixtures`, or run:

```powershell
curl.exe --include http://127.0.0.1:8081/dev/marketdata/fixtures
```

The response is deterministic synthetic data, not a live quote. This route is not registered outside the development environment.

Market Data runs bounded retention passes on startup and daily when its database is configured: candle rows are kept for 365 days and successfully published outbox rows for 30 days. Unpublished outbox records and candle backfill cursors are not removed; see [ADR 0014](docs/decisions/0014-market-data-retention.md). Operational metrics are available at `GET /metrics` on a separate listener (`127.0.0.1:9091` by default); production requires an explicit private-network `CHIRYPTO_MARKETDATA_METRICS_ADDR`. See the [Market Data dashboard and scrape notes](docs/observability/README.md).

Live Market Data polling is disabled by default. To enable the private/local CoinLore collector, set `CHIRYPTO_MARKETDATA_POLL_ENABLED=true` and optionally `CHIRYPTO_MARKETDATA_POLL_INTERVAL=5m` (minimum `1s`, maximum `24h`); a migrated Market Data database must be configured. Instances use a PostgreSQL advisory lock so only one polls at a time, and CoinLore provider IDs are recorded for review before quotes or candles are ingested. Daily candles use a bounded recent-history backfill and UTC gap cursor; candle events are not published yet. Do not enable broader display or redistribution until provider terms have been reviewed.

The initial PostgreSQL bootstrap creates separate `app_db`, `market_db`, and `alert_db` databases and service roles on the first initialization of its data volume, and prevents each role from connecting to another service's database. `task db:migrate` runs the pinned Goose CLI against each service database; the Market Data migrations create canonical assets, provider-to-canonical mapping review records, latest quote snapshots, a transactional quote outbox, daily candle observations, and backfill cursors in `market_db`. Candle rows are not yet published as events. See [authentication setup](docs/authentication.md) for routes and signing/derivation key configuration. Development/test may use ephemeral auth keys when none are configured; production must use secret-managed keys. To re-run the first-start bootstrap after changing credentials, remove the local volumes only with the destructive command above.

Run `task contracts:check` to lint the OpenAPI and Protobuf contracts, verify that repeated descriptor generation is byte-for-byte identical, and run JSON-schema sanity tests. Run `task db:contracts:check` to generate SQLC code when `sqlc.yaml` exists and validate available Goose migrations. The contract check requires Node.js `22.12+`/npm and downloads pinned CLI versions on first use. The generated `marketdata.binpb` file is ignored by Git. These contracts do not imply that public market query RPCs, public market REST routes, or WebSocket handlers exist; Market Data currently exposes gRPC health and a development-only fixture route. Each service binary supports `--version`; `task build BUILD_VERSION=... BUILD_COMMIT=...` embeds build identifiers (defaults are `dev` and `unknown`).

## Documentation

| Document | What it covers |
|---|---|
| [Implementation roadmap](docs/11-implementation-roadmap.md) | Phases, milestones, deliverables, and exit criteria |
| [Market-data provider matrix](docs/market-data-provider-matrix.md) | Synthetic fixture details and live-provider approval checklist |
| [ADR 0007](docs/decisions/0007-market-data-domain-and-fixture.md) | Canonical market identity, mapping review, and fixture boundary |
| [ADR 0008](docs/decisions/0008-coinlore-private-local-adapter.md) | CoinLore provider contract and private/local-use limits |
| [ADR 0010](docs/decisions/0010-marketdata-poll-leadership.md) | Opt-in scheduled collection and PostgreSQL poll leadership |
| [ADR 0013](docs/decisions/0013-market-candle-backfill.md) | Daily candle persistence and UTC gap backfill policy |
| [ADR 0014](docs/decisions/0014-market-data-retention.md) | Candle and published outbox retention policy |
| [ADR 0015](docs/decisions/0015-market-data-observability.md) | Market Data metrics endpoint and dashboard decision |
| [Market Data observability](docs/observability/README.md) | Prometheus scraping, Grafana dashboard, and endpoint exposure guidance |
| [System architecture](docs/02-system-architecture.md) | Service responsibilities, communication, ownership, and resilience |
| [Security architecture](docs/06-security-architecture.md) | Threat model, authentication, authorization, and security controls |
| [Authentication](docs/authentication.md) | Current auth endpoints, key configuration, rotation and limitations |
| [Infrastructure](docs/08-kubernetes-and-infrastructure.md) | Local development, containers, Kubernetes, and deployment learning path |
| [Event contracts](docs/event-contracts.md) | Event envelope, subjects, and delivery expectations |
| [WebSocket protocol](docs/websocket-protocol.md) | Message schemas and connection lifecycle |
| [Agent guidelines](AGENTS.md) | Engineering, security, testing, and scope rules for coding work |

## Data and provider caution

Market data is not automatically licensed for redistribution. Before using a provider in a client-facing experience, verify and document its current terms for attribution, display, caching, storage, historical retention, and redistribution. Keep provider credentials on the backend, and show data source and freshness so cached or delayed values are not presented as guaranteed live quotes.
