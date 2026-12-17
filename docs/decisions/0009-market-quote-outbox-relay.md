# ADR 0009: Market quote outbox relay

- Status: Accepted — owner approved on 2026-12-17
- Date: 2026-12-16

## Context

Phase 7 persists quote snapshots and their versioned events in one Market Data database transaction. A broker outage must not lose those events, and multiple Market Data instances must not publish the same pending row concurrently under normal operation. JetStream publication and PostgreSQL acknowledgement cannot be made atomic together.

## Decision

- Claim pending events in bounded batches using PostgreSQL `FOR UPDATE SKIP LOCKED` and an expiring per-claim lease. A lease token fences acknowledgements from a worker whose claim was replaced.
- Publish each event to the subject in `event_type`, using the stable event UUID as JetStream's message ID, and wait for the JetStream publish acknowledgement before setting `published_at`.
- Normalize quote timestamps to PostgreSQL's microsecond precision before building the persisted event, so the event body and `timestamptz` outbox metadata remain consistent after a database round-trip.
- Schedule failed attempts with exponential delay capped at five minutes. Attempts continue without an automatic terminal discard so broker downtime cannot permanently remove events from delivery; operators must monitor repeated relay failures.
- Keep the long-lived Market Data NATS connection retrying without a fixed attempt limit (`MaxReconnects(-1)`). Readiness reports broker disconnection; pending outbox rows remain retryable until JetStream acknowledges publication.
- Keep stream provisioning outside the Market Data process. Configure its NATS identity with publish permission only for the supported quote subject; it must not create or alter stream configuration. Deployments must provision a JetStream stream that captures `market.quote.updated.v1`.
- Preserve at-least-once semantics. If the broker acknowledges but the database update fails, the event will be published again after the lease expires; downstream consumers must deduplicate by `event_id`.

## Consequences

- Broker outages leave quote events durable and retryable; relay work is bounded by the batch size, per-publish timeout, database operation timeout, and lease duration.
- Long-lived processes do not give up reconnecting after a fixed number of failed NATS connection attempts; normal application shutdown closes the connection.
- JetStream's message-ID deduplication is an optimization, not a replacement for consumer-side deduplication or an exactly-once guarantee.
- Missing stream configuration is reported as a publish failure and leaves the row pending; readiness currently checks NATS connectivity, not stream existence.
- This decision does not add provider polling, leader election for poll schedules, candle persistence, or public market APIs.