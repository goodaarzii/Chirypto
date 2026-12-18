# ADR 0021: Realtime gateway metrics

- Status: Accepted
- Date: 2026-12-18

## Context

The Realtime Gateway needs operational visibility into authenticated connection load and quote-delivery behavior. Metrics must not reveal user/resource identities or be exposed through the public WebSocket listener.

## Decision

- Expose Prometheus-format metrics at `/metrics` on a dedicated Realtime HTTP listener, defaulting to `127.0.0.1:9092`; require `CHIRYPTO_REALTIME_METRICS_ADDR` explicitly in production and restrict it to a trusted scrape network.
- Record active authenticated connections, handshake outcomes, inbound application-message types, and quote-delivery outcomes.
- Restrict all metric labels to fixed enumerations. Do not label by user, asset, event, correlation/request ID, payload, URL, or error text.
- Keep metrics process-local; this does not add tracing or correlation IDs to WebSocket message spans.

## Consequences

- Operators can monitor connection and delivery volume without putting a scrape endpoint on the public WebSocket listener.
- Metrics reset on process restart and do not replace structured logs, distributed tracing, or durable delivery state.
- Browser Origin/authentication policy, global rate limits, and WebSocket trace correlation remain separate Phase 9 work.