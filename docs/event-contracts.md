# Event contracts

The common JSON Schema envelope is `api/events/v1/envelope.schema.json`. Each event carries a stable event ID, event type, schema version, occurrence time, producer, correlation ID, optional causation ID, and an event-specific payload. Producers must not include credentials, secrets, or unnecessary personal data in the envelope or payload.

Initial NATS subjects follow the architecture document:

- `market.quote.updated.v1`
- `market.candle.closed.v1`
- `market.provider.status_changed.v1`
- `app.alert_rule.upserted.v1`
- `app.alert_rule.deleted.v1`
- `alert.triggered.v1`
- `notification.delivery.updated.v1`

`market.quote.updated.v1` uses the payload schema in `api/events/v1/market.quote.updated.v1.schema.json`. Its price is an exact decimal string, and its payload preserves provider identity, provider event time, receive/process times, and freshness. The Market Data relay publishes to the subject named by `event_type`, uses `event_id` as JetStream's message ID, and marks the outbox row published only after JetStream acknowledges it. A crash between broker acknowledgement and the database update can produce a duplicate, so consumers must deduplicate by event identity. Relay rows use expiring database leases and capped exponential retry delays and remain durable while the broker is unavailable. Operations must provision a JetStream stream that captures this subject; the service does not create or alter stream configuration. The Realtime Gateway uses an independent Core NATS subscription per process for best-effort live fan-out; it does not create a durable consumer or acknowledge events, and clients recover missed updates from REST snapshots. Its bounded event-ID cache suppresses recent duplicates but does not promise exactly-once delivery. The `market.candle.closed.v1` subject is reserved, but candle persistence does not yet write candle events to the outbox; its payload schema and producer are not implemented. Other event-specific payload schemas and producers/consumers are not implemented yet. JetStream delivery is at least once, not exactly once. Consumers must commit their side effect before acknowledging a durable message.