# ADR 0034: Local OpenTelemetry Collector and telemetry routing

- Status: Accepted
- Date: 2026-12-26

## Context

Market Data and Realtime already expose private Prometheus-format metrics, and API/Alert Worker metrics now use the same per-service listener contract. W3C trace context is propagated, but spans were not exported. The next observability increment needs a local collection path without introducing the later Prometheus/Grafana deployment or claiming durable trace storage. This ADR records Collector routing; trace coverage across service and event boundaries is specified separately in ADR 0035.

## Decision

- Preserve each service's private Prometheus `/metrics` listener and have the local Collector scrape API, Market Data, Realtime, and Alert Worker; do not convert the service metric contract to OTLP push.
- Add a local Compose-only `otel/opentelemetry-collector-contrib:0.167.0` service. The Collector receives OTLP spans, applies bounded memory/batch processors, exports spans to the development-only basic `debug` exporter, and exposes aggregated metrics through a private Prometheus-format endpoint for the later Prometheus phase.
- Host-run services opt into OTLP/gRPC export through `CHIRYPTO_OTEL_EXPORTER_OTLP_ENDPOINT`. The application exporter is disabled when unset, uses a bounded batch queue, and configuration permits only loopback/private destinations in development/test. Plaintext OTLP export is rejected in production until TLS and destination policy are designed.
- Bind host-published OTLP and Collector Prometheus ports to loopback. Keep service metric endpoints unpublished; the Collector reaches them through an explicit private host scrape address and Compose host-gateway mapping.
- Keep W3C trace propagation, but do not add baggage. This Collector decision itself does not define additional span coverage; production backends, SLOs, alert rules, dashboards, runbooks, and recovery work remain out of scope.

## Consequences

- The local Collector provides one scrape target for a future Prometheus deployment and a diagnostic destination for existing spans, while retaining direct per-service scrape compatibility.
- Host services must bind their metrics listeners to a private address reachable from the Compose host-gateway when Collector scraping is enabled; loopback defaults remain appropriate when scraping is disabled.
- Debug span output is ephemeral container logging, not durable trace retention. Collector configuration and local smoke tests do not establish production readiness or deployment security.

## References

- [OpenTelemetry Collector Contrib v0.167.0 release](https://github.com/open-telemetry/opentelemetry-collector-releases/releases/tag/v0.167.0)
- [OpenTelemetry Go exporters](https://opentelemetry.io/docs/languages/go/exporters/)