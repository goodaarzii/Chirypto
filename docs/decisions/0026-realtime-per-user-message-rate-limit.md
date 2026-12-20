# ADR 0026: Realtime per-user inbound message rate limit

- Status: Accepted
- Date: 2026-12-20

## Context

The per-connection inbound token bucket in [ADR 0023](0023-realtime-inbound-message-rate-limit.md) limits one noisy WebSocket, but a user can multiply that allowance by opening multiple connections or reaching different Realtime replicas. The gateway already uses authenticated Redis for shared per-user budgets.

## Decision

- Keep the per-connection token bucket as a local guard, and also apply an atomic Redis token bucket keyed by the validated user ID.
- This adds shared enforcement to ADR 0023 and supersedes only its decision not to apply a Redis limit across connections; the existing per-connection behavior remains unchanged.
- Use the existing policy of a burst of 100 text messages and a refill rate of 10 messages per second. The shared budget spans all of a user's connections and Realtime replicas.
- Use Redis server time and update token state atomically. Do not trust a client-supplied identity or add a new service/dependency.
- Close a connection with WebSocket status 1008 when either message budget is exhausted. If Redis cannot enforce the shared budget, close with status 1013; do not fail open.
- Do not treat this as an IP limit: invalid or unauthenticated handshake attempts and simultaneous-connection admission remain separate concerns.

## Consequences

- Multiple connections cannot multiply the authenticated user's message burst/refill budget.
- Each accepted inbound text frame requires a bounded Redis operation; Redis errors interrupt that connection, while quote delivery on already-established connections remains independent.
- Edge/IP controls and a simultaneous-connection cap may still be needed for broader abuse protection.