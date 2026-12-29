# ADR 0035: End-to-end trace context across services and events

- Status: Accepted
- Date: 2026-12-26

## Context

HTTP handlers and gRPC server/client boundaries already use OpenTelemetry instrumentation, but outbound provider calls and asynchronous NATS event flows did not consistently produce connected spans. A transactional outbox separates event creation from publication, so trace context must survive that boundary without changing event payload contracts.

## Decision

- Use W3C Trace Context (`traceparent`) only. Do not accept, store, or forward baggage.
- Instrument HTTP handlers, outbound provider HTTP requests, gRPC servers and clients, NATS publishers and consumers, and the Market Data collection poll with OpenTelemetry spans.
- Persist the originating `traceparent` in a dedicated outbox column in the same transaction as the event. The relay injects it into the NATS message header; consumers extract it and execute event processing under a consumer span. Keep it out of the JSON event envelope and payload schemas.
- Use the extracted parent context for asynchronous processing to preserve trace continuity. Trace propagation must not affect delivery, retry, acknowledgement, or idempotency behavior.
- Restrict span attributes to bounded operation and destination categories. Never record event/message IDs, user or asset identifiers, payloads, URLs, credentials, or error text.

## Consequences

- HTTP/gRPC calls and NATS event handling can be followed across service boundaries when OTLP export is enabled; existing outbox data created before the migration uses an empty trace context and is processed normally.
- Trace context is observability metadata persisted with pending outbox rows and forwarded only as a NATS header. Invalid inbound context is ignored by the W3C propagator.
- The local Collector remains diagnostic-only; this decision does not add durable trace storage or define production OTLP transport security.

## References

- [W3C Trace Context](https://www.w3.org/TR/trace-context/)
- [OpenTelemetry messaging semantic conventions](https://opentelemetry.io/docs/specs/semconv/messaging/)
- [ADR 0034: Local OpenTelemetry Collector and telemetry routing](0034-otel-collector-and-telemetry-routing.md)