# ADR 0022: Realtime per-user subscription budget

- Status: Accepted
- Date: 2026-12-19

## Context

Per-connection limits alone allow one authenticated user to multiply Realtime Gateway memory and quote fan-out by opening additional connections. The gateway has no business database, and the limit must apply across replicas without creating a new service or changing the WebSocket message shape.

## Decision

- Enforce at most 100 active `(connection, asset)` entries per authenticated JWT subject across all Realtime replicas. The same asset on one connection counts once even when referenced by overlapping subscriptions; the same asset on another connection counts as another entry because it causes additional fan-out.
- Use one shared Redis hash per user and atomic Lua operations to reserve and release entries. Reserve only assets not already active on that connection, and only after canonical asset validation succeeds.
- Set each reservation expiry to the verified JWT expiry plus one minute. Redis uses its server clock; the hash expires at the latest active reservation. On unsubscribe, release only assets whose final local subscription is being removed. On disconnect, release all entries for that connection.
- Fail closed for new asset reservations: return `RATE_LIMITED` when the budget is exhausted and `RATE_LIMIT_UNAVAILABLE` when Redis is unavailable. Existing quote delivery continues during an outage; unsubscribe still removes local state, so a failed Redis release may temporarily retain quota until its lease expires.
- Require Redis configuration for Realtime in production and include it in readiness checks. Do not log user identifiers or expose Redis errors to WebSocket clients.

## Consequences

- The cap is consistent across replicas, while per-connection subscription and asset limits remain local and unchanged.
- A process crash can leave quota reserved only until JWT expiry plus the bounded one-minute grace period.
- Redis availability is required to add active asset entries; new subscriptions are unavailable during a Redis outage rather than bypassing the budget.