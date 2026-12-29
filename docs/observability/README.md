# Local observability

## Private service metrics

Every service exposes Prometheus-format `GET /metrics` on a dedicated private listener, separate from its public HTTP, gRPC, or WebSocket listener. Defaults are loopback-only; production requires the service-specific address explicitly and configuration rejects wildcard/public metric binds. Do not expose these unauthenticated endpoints through public ingress.

| Service | Default scrape address | Configuration |
|---|---|---|
| API | `127.0.0.1:9093` | `CHIRYPTO_API_METRICS_ADDR` |
| Market Data | `127.0.0.1:9091` | `CHIRYPTO_MARKETDATA_METRICS_ADDR` |
| Realtime | `127.0.0.1:9092` | `CHIRYPTO_REALTIME_METRICS_ADDR` |
| Alert Worker | `127.0.0.1:9094` | `CHIRYPTO_ALERTWORKER_METRICS_ADDR` |

API request metrics use normalized `ServeMux` route templates, a fixed HTTP method allowlist, and status classes; unmatched paths are all reported as `unmatched`. Alert Worker processing, retry/dead-letter, and acknowledgement metrics use fixed outcome categories. Market Data freshness metrics classify quotes using the existing canonical policy and `EventTime`; age is derived from that timestamp and clamped to zero for future timestamps within the policy's tolerated skew. Provider, dataset, rejection, NATS operation, and outcome labels are normalized to fixed values. No metric labels contain user/asset/event/request IDs, symbols, URLs, payloads, or error text.

The existing Market Data signals cover ingestion, provider circuit state, persistence, outbox, retention, query/cache outcomes, and quote freshness. Realtime signals cover active authenticated WebSocket connections, handshake outcomes, inbound application-message types, and quote-delivery outcomes. NATS operation metrics cover connect/health, publish, consumer setup/fetch, acknowledgement, negative acknowledgement, termination, and subscription outcomes. Metrics are process-local and reset on restart. The provisioned Market Data dashboard includes quote freshness and age; the Service Operations dashboard covers API, Alert Worker, NATS, and Realtime signals.

The quote relay publishes to `market.quote.updated.v1` but intentionally does not create or alter JetStream streams. Provision a stream that captures this subject according to [ADR 0009](../decisions/0009-market-quote-outbox-relay.md); if it is missing, events remain pending in PostgreSQL and are retried. The end-to-end integration test creates and removes a uniquely named in-memory stream and does not provision a permanent local or deployment stream.

## Trace context and boundaries

HTTP handlers use OpenTelemetry HTTP server instrumentation; outbound CoinLore requests use an instrumented HTTP transport. The Market Data gRPC server and its Realtime/API/Alert Worker clients use gRPC stats handlers. NATS publishers create producer spans and inject W3C `traceparent` into message headers; durable outbox rows retain that context separately from event JSON, and NATS consumers create consumer spans before running processing under the extracted context. Market Data collection polls are represented by an internal span. This scope follows [ADR 0035](../decisions/0035-end-to-end-trace-context.md).

Propagation is W3C trace context only: baggage is not accepted, persisted, or forwarded. Span attributes are limited to operation and fixed destination categories; IDs, URLs, payloads, credentials, and error text are excluded. Export remains opt-in through `CHIRYPTO_OTEL_EXPORTER_OTLP_ENDPOINT` and the local Collector described below.

## Local Collector flow

```mermaid
graph LR
  S[Host services] -->|private Prometheus scrape| C[OTel Collector]
  S -->|OTLP spans| C
  C -->|private Compose endpoint :8889/metrics| P[Prometheus]
  P -->|PromQL| G[Grafana]
```

`compose.yaml` adds the pinned local image `otel/opentelemetry-collector-contrib:0.167.0`. Its Prometheus receiver scrapes all four private service listeners through the Compose host-gateway address. The OTLP receiver accepts gRPC and HTTP inside the Compose network; host-published receiver ports bind only to `127.0.0.1`. Prometheus `3.17.0` scrapes only the Collector at `otel-collector:8889`, preserving the original service `job` labels with `honor_labels`. The Prometheus UI is available at `http://127.0.0.1:9090` (or the configured loopback host port); its local TSDB retains at most seven days or 1 GB of data in a named Compose volume. Grafana `13.4.1` uses the provisioned Prometheus datasource over the Compose network. Its authenticated UI is loopback-only at `http://127.0.0.1:3001` (or the configured port), and its admin password must be set as `CHIRYPTO_GRAFANA_ADMIN_PASSWORD` in the ignored `.env`. The Collector's Prometheus exporter remains loopback-published at `http://127.0.0.1:8889/metrics` for local inspection, but service metrics are not published directly. These routing, access, and retention decisions are recorded in [ADR 0036](../decisions/0036-local-prometheus-grafana.md).

## Provisioned dashboards

Grafana provisions the `Chirypto Market Data` dashboard, including provider, outbox, freshness classification, and quote-age views, plus `Chirypto Service Operations`, covering service scrape health, normalized API routes/status classes and latency, Alert Worker processing/retries/acknowledgements, bounded NATS operation outcomes, and Realtime connection/handshake/delivery behavior. Dashboard queries use the fixed labels documented above; they do not include IDs, arbitrary paths, payloads, or error strings. The [initial SLI/SLO and error-budget proposal](sli-slo-proposal.md) is a draft for owner review; no target is adopted. Dashboards do not define alert rules; the local rules are maintained separately below.

## Local alert rules

Prometheus loads [`deploy/local/alert-rules.yaml`](../../deploy/local/alert-rules.yaml) and evaluates local alerts for scrape failures, elevated API 5xx responses, provider poll/circuit failures, stale quote reads, NATS operation failures, Alert Worker processing failures, and Realtime server-side quote write failures. Expressions use existing bounded metric labels; each alert carries `review_status="provisional"`. Ratios, minimum sample counts, and hold durations are review-only operator choices, not approved SLOs or burn-rate policies.

Review current alert state at `http://127.0.0.1:9090/alerts`. No Alertmanager or notification receiver is configured, so firing alerts are visible only in local Prometheus and do not page or notify anyone. A missing metric series is not interpreted as success; start the relevant host service and verify its scrape target before relying on its metric-based alerts. Production alert delivery/routing and deployment-specific thresholds or procedures remain unverified and require owner review.

The [local operations runbooks](runbooks.md) cover provider and dependency response, application rollback decision checks, and credential-rotation boundaries. The [RPO/RTO proposal](recovery-policy.md) is provisional and awaits owner review; no production recovery objective is approved or verified.

Trace export is opt-in. Set `CHIRYPTO_OTEL_EXPORTER_OTLP_ENDPOINT=127.0.0.1:4317` for host-run services when the local Collector is running. The application uses OTLP/gRPC with a bounded batch processor; the endpoint is restricted to loopback/private addresses and is rejected in production until a production TLS/destination policy is designed. The Collector's `debug` exporter emits basic span diagnostics to its container logs only. It is not durable trace storage. W3C trace context is propagated across the instrumented service and event boundaries; baggage is neither accepted nor forwarded.

To enable container scraping of host-run processes, choose a private host address reachable from Docker's host-gateway and use the same address for `CHIRYPTO_OTEL_SCRAPE_HOST` and all four service metrics variables in `.env`. For example, replace `192.168.1.10` in `.env.example` with that actual private address; do not use `0.0.0.0` or a public address. Without this opt-in, service metrics keep their loopback defaults and the Collector targets will not be reachable from its container.

Local validation and smoke-check sequence (PowerShell):

1. Copy `.env.example` to `.env`, replace the local-only credential placeholders (including a unique Grafana admin password), and configure the private scrape and OTLP addresses above.
2. With Docker Desktop running, run `task infra:validate` to validate Compose, the pinned Collector and Prometheus configurations, alert-rule syntax, and synthetic rule tests, then `task infra:up`.
3. Start the API, Market Data, Realtime, and Alert Worker using their normal Taskfile run tasks; ensure their local database/broker prerequisites are ready where enabled.
4. Open `http://127.0.0.1:9090/targets` and confirm the Collector target is up; query `up{job=~"chirypto-(api|marketdata|realtime|alertworker)"}` to check each service scrape.
5. Sign in to `http://127.0.0.1:3001` as `admin` with `CHIRYPTO_GRAFANA_ADMIN_PASSWORD` and open both provisioned dashboards.
6. With OTLP export enabled, make a request that creates an existing HTTP/gRPC span and inspect `docker compose logs otel-collector` for the basic span diagnostic.

The above is local validation only. Prometheus TSDB and Grafana's local database volumes are not backups or durable production telemetry storage. Production deployment, secured remote OTLP, adoption of SLI/SLO targets, production alert delivery and rollback/rotation procedures, approval of RPO/RTO candidates, and production backup/recovery remain deferred and unverified.