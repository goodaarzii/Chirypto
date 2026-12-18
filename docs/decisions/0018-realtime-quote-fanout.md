# ADR 0018: Realtime quote fan-out

- Status: Accepted
- Date: 2026-12-18

## Context

The Realtime Gateway needs to deliver Market Data quote events to every gateway replica with matching process-local WebSocket subscriptions. It has no durable business database, and clients already recover authoritative state through the versioned REST API. A single queue consumer would distribute an event to only one replica, while durable replay is not required for an incremental quote stream.

## Decision

Each gateway process uses its own Core NATS subscription to `market.quote.updated.v1`; subscriptions are not placed in a queue group. The subscriber validates the event envelope and quote payload before broadcasting to matching local connections. It acknowledges no durable work and relies on a fresh REST snapshot after connection or reconnection.

The gateway keeps a bounded process-local cache of the most recent 4,096 event IDs to suppress recent duplicate deliveries. This is not an exactly-once guarantee. Each WebSocket connection has a single 32-message outbound queue shared by control responses and quote updates. If that queue fills, the gateway closes the connection with status 1013 rather than allowing memory use to grow without bound.

## Consequences

- Every replica receives live quote events independently, without a shared queue-group delivery split.
- Updates can be missed during disconnection, overload, or broker outages; REST remains authoritative for recovery.
- Duplicate suppression is local and bounded, so an old duplicate may be delivered after its event ID ages out of the cache.
- The Core NATS subscription uses bounded pending limits; it does not create durable consumer state or expose a new database dependency.
- Browser authentication, global connection/rate limits, heartbeat policy, and canonical asset-existence checks remain separate follow-up work.