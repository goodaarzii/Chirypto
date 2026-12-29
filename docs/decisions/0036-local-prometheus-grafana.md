# ADR 0036: Local Prometheus and Grafana observability

- Status: Accepted
- Date: 2026-12-28

## Context

The local OpenTelemetry Collector already scrapes the four services' dedicated private Prometheus-format endpoints and exposes the combined metrics on its Compose network. A Prometheus-format endpoint and a Market Data dashboard existed, but there was no local Prometheus time-series store or Grafana provisioning. Phase 15 tasks 4–5 require local metric querying and operational dashboards without adding alert/SLO policy or production deployment.

## Decision

- Add pinned local Prometheus `3.17.0` and Grafana `13.4.1` Compose services; keep them development-only.
- Configure Prometheus to scrape only `otel-collector:8889` over the private Compose network. Enable `honor_labels` so the Collector's bounded service `job` labels remain queryable. Do not have Prometheus scrape the service listeners directly.
- Bind Prometheus and Grafana host ports to `127.0.0.1`; do not publish service metrics endpoints beyond their existing private configuration. Grafana requires a local admin password from the ignored `.env`, disables anonymous access and sign-up, and provisions Prometheus as a read-only datasource.
- Bound Prometheus retention to seven days or 1 GB and constrain container resources. Keep Prometheus and Grafana state in local named volumes; these are convenience storage, not backups or durable production telemetry.
- Provision the existing Market Data dashboard with freshness/age panels and a Service Operations dashboard for API, Alert Worker, NATS, and Realtime metrics. Use only the existing normalized routes and finite classification/operation labels; dashboards define no alert rules or SLI/SLO targets.
- Defer production image digests, external access/authentication, durable storage, production alert delivery/routing, adopted SLOs, and deployment-specific network policy to later work. Local Prometheus rules remain review-only and use provisional thresholds.

## Consequences

- Developers can query Collector-exported metrics in Prometheus and use pre-provisioned Grafana dashboards without exposing service metric listeners publicly.
- A local scrape target can remain down until host-run services bind to a private address reachable from the Collector container; this is configured through the existing scrape-host and per-service metric-address settings.
- Local `.env` must contain `CHIRYPTO_GRAFANA_ADMIN_PASSWORD` before Compose configuration/startup. Prometheus and Grafana host UIs remain loopback-only.
- Local TSDB and Grafana volume contents are disposable development state. No production readiness, durable telemetry, backup, SLO, or alerting claim follows from this ADR.

## References

- [Prometheus releases](https://github.com/prometheus/prometheus/releases)
- [Grafana releases](https://github.com/grafana/grafana/releases)
- [Grafana provisioning](https://grafana.com/docs/grafana/latest/administration/provisioning/)
- [Grafana Docker configuration](https://grafana.com/docs/grafana/latest/setup-grafana/configure-docker/)
- [ADR 0034: Local OpenTelemetry Collector and telemetry routing](0034-otel-collector-and-telemetry-routing.md)