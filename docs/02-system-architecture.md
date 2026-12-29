# 02 — System architecture

## 1. Architecture style

Use a **service-oriented monorepo** with four independently deployable backend components and clearly separated bounded contexts.

This is not a mandate to distribute every package into its own service. The initial services are selected because their runtime behavior differs:
- API handles user-facing request/response traffic.
- Market Data handles provider polling, normalization, storage and internal market queries.
- Realtime Gateway holds long-lived WebSocket sessions.
- Alert Worker performs durable asynchronous evaluation and notification work.

A monorepo keeps shared contracts and bounded contexts discoverable while deployment units remain independently buildable. Do not share database tables across service ownership boundaries.

## 2. Context and container view

```mermaid
flowchart TB
    Android[Android app]
    iOS[iOS app]
    Web[React web app]
    Ingress[Ingress / TLS edge]
    API[Public API]
    RT[Realtime Gateway]
    MD[Market Data]
    Collector[Collector workload]
    Query[Market Query gRPC]
    PGApp[(App PostgreSQL)]
    PGMarket[(Market PostgreSQL)]
    PGAlert[(Alert PostgreSQL)]
    Redis[(Redis)]
    NATS[(NATS JetStream)]
    Worker[Alert Worker]
    Providers[Approved market-data providers]
    Push[Push provider]

    Android --> Ingress
    iOS --> Ingress
    Web --> Ingress
    Ingress --> API
    Ingress --> RT
    API --> PGApp
    API --> Redis
    API --> Query
    RT --> Query
    RT --> Redis
    Collector --> Providers
    Collector --> PGMarket
    Collector --> NATS
    Query --> PGMarket
    Query --> Redis
    API --> NATS
    NATS --> RT
    NATS --> Worker
    Worker --> PGAlert
    Worker --> Push
```

Ingress exposes only the intended HTTPS and WSS entry points. PostgreSQL, Redis and NATS are internal-only. Market Query is internal gRPC and is not exposed publicly.

## 3. Service responsibilities and ownership

### 3.1 Public API

**Owns:** users, credentials, sessions, profile/preferences, watchlists, alert rule definitions, device registrations, API idempotency records, and short-lived browser WebSocket tickets.

**Responsibilities:** versioned REST API (`/api/v1`); authentication and authorization; request validation and pagination; watchlist and alert management; market read aggregation through internal Market Data gRPC; cache-friendly response shaping; transactional outbox for events such as alert rule changes; API rate limits and request budgets, including a shared Redis market-read IP budget.

**Must not:** call market-data providers directly from a user request handler; own provider mapping logic; query Market Data's database directly; contain WebSocket connection state; perform long-running alert evaluation in the request path.

### 3.2 Market Data

**Owns:** canonical assets, provider-to-canonical mappings, exchanges, markets/trading pairs, normalized quotes, supported OHLCV candles, provider health, ingestion cursors and market-event outbox.

**Responsibilities:** provider adapter interfaces; polling/scheduling and quota-aware collection; provider payload validation; identity mapping; normalization and quality checks; historical candle upsert and correction policy; internal gRPC query API; Redis cache population/invalidation; transactional event publication using an outbox.

The query and collector roles may be separate Kubernetes Deployments built from the same service code/image. This permits independent resource settings and scaling without inventing another domain service.

### 3.3 Realtime Gateway

**Owns:** no durable business database. Connection state is process-local; one-time browser tickets, shared pre-authentication IP and per-user handshake/message-rate counters, simultaneous-connection leases, and subscription reservations use Redis.

**Responsibilities:** WSS handshake and authentication; single-use browser-ticket redemption bound to an exact Origin; shared pre-authentication limit of 60 handshake attempts per derived client IP per minute, per-user limit of 20 authenticated attempts per minute, five active connections, and inbound-message token bucket; canonical asset validation through the internal Market Data query API; per-connection limits and a shared 100 active-asset-entry budget per authenticated user; quote update fan-out; heartbeat, idle timeout, write deadline and slow-client handling; bounded outbound buffers; connection metrics; graceful shutdown and reconnect semantics. The gateway uses the socket peer by default and trusts forwarded IP chains only when the immediate peer matches explicitly configured trusted-proxy CIDRs; TLS ingress throttling remains an additional deployment control.

Realtime is a delivery layer, not a source of truth. If a client misses an event, it fetches the latest snapshot through REST.

### 3.4 Alert Worker

**Owns:** alert-rule projection, evaluation cursor/deduplication records, trigger history, notification attempts and delivery state.

**Responsibilities:** durable consumption of market quote and alert-rule-change events; idempotent projection updates; deterministic rule evaluation; cooldown/debounce policy; trigger creation in a transaction; notification delivery with bounded retries; dead-letter handling and replay support.

The API owns authoritative alert configuration. The worker maintains an event-driven projection to avoid querying API-owned tables. This is eventual consistency and must be documented.

## 4. Service communication

| From | To | Protocol | Purpose |
|---|---|---|---|
| Mobile/web | Public API | HTTPS REST | User data and market read façade |
| Mobile/web | Realtime Gateway | WSS | Normal quote updates |
| Public API | Redis | Authenticated internal connection | Auth and market-read IP rate limits and hashed, short-lived WebSocket ticket issuance |
| Public API | Market Data | Internal gRPC | Market overview, asset quote, candles |
| Realtime Gateway | Market Data | Internal gRPC | Canonical asset validation for subscriptions |
| Realtime Gateway | Redis | Authenticated internal connection | Atomic ticket redemption, pre-authentication IP and per-user handshake/message-rate limits, active-connection leases and active asset-subscription budget |
| Public API | NATS JetStream | Event publish via outbox relay | Alert rule lifecycle |
| Market Data | NATS JetStream | Event publish via outbox relay | Normalized market observations |
| Realtime Gateway | NATS | Independent consumer per gateway replica | Broadcast market updates |
| Alert Worker | NATS JetStream | Durable pull consumer | Durable alert evaluation |
| Alert Worker | Push provider | HTTPS | Device notification delivery |

### Why both REST and WebSocket?

REST provides an authoritative snapshot, pagination, caching, and recovery. WebSocket provides incremental quote updates. A client must not depend on WebSocket delivery for completeness.

### Why gRPC internally?

Market Data is a bounded service with typed query operations. Protobuf provides an explicit, versioned internal contract. Public clients do not need to know about gRPC.

## 5. Event design

Start with a small versioned subject set:
- `market.quote.updated.v1`
- `market.candle.closed.v1`
- `market.provider.status_changed.v1`
- `app.alert_rule.upserted.v1`
- `app.alert_rule.deleted.v1`
- `alert.triggered.v1`
- `notification.delivery.updated.v1`

Common envelope fields: `event_id`, `event_type`, `schema_version`, `occurred_at`, `producer`, `correlation_id`, optional `causation_id`, and `payload`.

No access tokens, secrets, or unnecessary personal data belong in event payloads.

### JetStream delivery model

Use durable JetStream consumers for alert evaluation and other work that must survive restarts. Use explicit acknowledgements and idempotent consumers. JetStream redelivers messages that are not acknowledged; therefore the system promises at-least-once delivery, not exactly-once business effects.

For realtime fan-out, each gateway replica receives its own independent Core NATS broadcast subscription; it is not a durable JetStream consumer and does not acknowledge quote events. The gateway applies bounded process-local duplicate suppression and per-connection outbound queues, disconnecting slow clients rather than buffering without limit. Missed transient quote updates are recovered by a REST snapshot after connect or reconnect. Do not use a single queue consumer group that distributes each quote to only one gateway pod when every pod has different connected clients.

## 6. Data ownership

Use one PostgreSQL cluster locally if convenient, but maintain database/schema and role boundaries:
- `app_db`: Public API owns read/write.
- `market_db`: Market Data owns read/write.
- `alert_db`: Alert Worker owns read/write.
- Realtime Gateway has no durable business schema.

In local development, these databases may run in one PostgreSQL container. In a hosted environment, they can be separate logical databases or managed instances. Services connect with distinct roles and least-privilege grants.

No service reads another service's tables. Use an API or an event-fed projection.

## 7. Resilience and failure boundaries

| Failure | Expected behavior |
|---|---|
| Provider slow/unavailable | Circuit breaker, backoff, last-known quote with stale state |
| Market DB unavailable | Market query degraded; ingestion stops safely; readiness fails |
| Redis unavailable | Bypass cache where safe with DB protection; API rate-limited actions, market reads, and browser ticket issuance fail closed; Realtime rejects IP-limited handshakes, ticket redemption, authenticated handshakes, connection admission, and new asset reservations, and closes connections when it cannot enforce the shared inbound-message limit; existing quote delivery and local unsubscribe continue |
| NATS unavailable | Outbox rows remain pending; durable events publish after recovery |
| Alert Worker unavailable | Events remain in stream; lag increases and is observable |
| Realtime Gateway pod restarts | Clients reconnect, authenticate, fetch snapshot, resubscribe |
| Push provider unavailable | Persist retry state; do not block quote processing |
| One API replica fails | Ingress routes to healthy replicas |

## 8. Scaling model

Scale each deployment for the resource it consumes:
- Public API: request concurrency and database pool.
- Market collector: provider quota, scheduled jobs and normalization throughput.
- Market query: read latency, cache hit ratio and DB load.
- Realtime Gateway: active connections, outbound message rate and memory per connection.
- Alert Worker: consumer lag, event rate and delivery latency.

HPA is not a substitute for provider quotas. Scaling collectors must not multiply provider polling. Use leader election or a centralized schedule/lease so only intended collectors execute a given provider poll job.

## 9. Architecture principles

- Keep public API stable while internal providers change.
- Keep database ownership explicit.
- Keep event schemas backward-compatible.
- Prefer snapshots plus updates to a pure stream.
- Make all background tasks bounded and cancellable.
- Introduce additional services only after a measurable boundary appears.
