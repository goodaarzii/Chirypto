# ADR 0015: Market Data ingestion observability

- Status: Accepted — owner approved on 2026-12-17
- Date: 2026-12-16

## Context

Phase 7 needs operational visibility into collection, persistence, provider quality, outbox delivery, retention, and CoinLore's circuit breaker. These signals must not expose provider payloads, provider asset IDs, or credentials, and the metrics endpoint must not share the public API listener.

## Decision

- Export bounded-cardinality OpenTelemetry metrics in Prometheus text format from a dedicated Market Data HTTP listener at `/metrics`.
- Bind to `127.0.0.1:9091` by default. Production requires an explicit `CHIRYPTO_MARKETDATA_METRICS_ADDR`; deployment must restrict scraping to the trusted monitoring network.
- Record collection counts/durations/outcomes, persisted observations, quality rejections by reason, outbox relay counts/durations/publications/retries, retention counts/outcomes, and the CoinLore circuit state/failure count.
- Do not use asset symbols, provider asset IDs, event IDs, correlation IDs, URLs, or error strings as metric labels.
- Provide a Grafana dashboard definition under `docs/observability/`; deployment remains responsible for provisioning Prometheus and Grafana.

## Consequences

- Operators can alert on failures, stalled polling, outbox delivery, and provider circuit state without querying application tables.
- Metrics are process-local and reset at restart; they do not replace durable health state or distributed traces/logs.
- The endpoint is not authenticated. It must remain on a private interface/network and must not be exposed through an internet-facing ingress.