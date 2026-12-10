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

The design documents describe a Go monorepo with a versioned public REST API (`/api/v1`) and distinct responsibilities for Public API, Market Data, Realtime Gateway, and Alert Worker. The proposed supporting technologies include PostgreSQL, Redis, NATS JetStream, gRPC/Protocol Buffers, and OpenAPI. This is a target architecture to approach in bounded milestones—not a requirement to build every component before delivering useful API behavior. Provider selection and implementation details remain open where the roadmap calls for review.

## Current status

The repository has a Go toolchain foundation and is starting Phase 2 local infrastructure. `compose.yaml` defines PostgreSQL, Redis, and NATS JetStream with persistent volumes, localhost-only ports, authentication, and health checks. The four Go entry points remain scaffolds that print a message and exit; there is no functional API, worker, or provider integration yet. The roadmap is a guide; complete one reviewed milestone or vertical slice at a time, and do not silently mark future work as done.

## Running locally

Install the tools described in [CONTRIBUTING.md](CONTRIBUTING.md). Copy `.env.example` to `.env` and replace each placeholder with a unique, URL-safe local value, then run `task infra:validate` and `task infra:up` from the repository root. The latter waits for PostgreSQL, Redis, and NATS health checks.

`task app:run` (or `go run ./cmd/api`) still runs the Public API scaffold, prints a message, and exits; HTTP behavior is not implemented yet. Other scaffolds are available as `task marketdata:run`, `task realtime:run`, and `task alertworker:run`. Use `task infra:status`, `task infra:logs`, and `task infra:down` to inspect, troubleshoot, and stop local dependencies. `task infra:down` preserves data. To intentionally delete all local database, cache, and JetStream data, run `docker compose down --volumes --remove-orphans`.

The initial PostgreSQL bootstrap creates separate `app_db`, `market_db`, and `alert_db` databases and service roles on the first initialization of its data volume. `task db:migrate` runs the pinned Goose CLI against each service database; migration folders are currently empty of SQL migrations, so no domain tables are created yet. To re-run the first-start bootstrap after changing credentials, remove the local volumes only with the destructive command above.

## Documentation

| Document | What it covers |
|---|---|
| [Implementation roadmap](docs/11-implementation-roadmap.md) | Phases, milestones, deliverables, and exit criteria |
| [System architecture](docs/02-system-architecture.md) | Service responsibilities, communication, ownership, and resilience |
| [Security architecture](docs/06-security-architecture.md) | Threat model, authentication, authorization, and security controls |
| [Infrastructure](docs/08-kubernetes-and-infrastructure.md) | Local development, containers, Kubernetes, and deployment learning path |
| [Agent guidelines](AGENTS.md) | Engineering, security, testing, and scope rules for coding work |

## Data and provider caution

Market data is not automatically licensed for redistribution. Before using a provider in a client-facing experience, verify and document its current terms for attribution, display, caching, storage, historical retention, and redistribution. Keep provider credentials on the backend, and show data source and freshness so cached or delayed values are not presented as guaranteed live quotes.
