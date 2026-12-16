# Market Data metrics and dashboard

The Market Data service exposes Prometheus-format metrics at `GET /metrics` on its separate listener. It binds to `127.0.0.1:9091` by default. Set `CHIRYPTO_MARKETDATA_METRICS_ADDR` to a private, scrape-reachable address when deploying; production startup requires the variable explicitly. Do not expose this unauthenticated endpoint through a public ingress.

The sample dashboard is `market-data-grafana-dashboard.json`. Import it into Grafana after configuring the Prometheus data source variable `DS_PROMETHEUS`, then configure Prometheus to scrape the Market Data metrics listener.

The quote relay publishes to `market.quote.updated.v1` but intentionally does not create or alter JetStream streams. Provision a stream that captures this subject according to [ADR 0009](../decisions/0009-market-quote-outbox-relay.md); if it is missing, events remain pending in PostgreSQL and are retried. The end-to-end integration test creates and removes a uniquely named in-memory stream and does not provision a permanent local or deployment stream.

Metrics are process-local. Provider circuit state and counters reset when the service restarts, so use logs and database/broker health checks alongside this dashboard. Metric labels intentionally omit asset/provider asset IDs, symbols, event IDs, correlation IDs, payloads, URLs, and error messages.