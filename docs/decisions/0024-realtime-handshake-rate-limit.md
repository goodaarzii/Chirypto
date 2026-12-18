# ADR 0024: Realtime authenticated handshake rate limit

- Status: Accepted
- Date: 2026-12-19

## Context

The gateway bounds subscriptions and inbound messages, but a user could churn authenticated WebSocket handshakes across connections or Realtime replicas, consuming authentication and socket setup resources.

## Decision

- After validating the JWT and before WebSocket upgrade, allow up to 20 `/ws` requests per user in a shared Redis fixed window of one minute.
- Return HTTP 429 with `Retry-After: 60` when the budget is exceeded; return a generic HTTP 503 when Redis is unavailable or the limiter is unconfigured, without exposing infrastructure errors.
- Use the validated JWT user ID as the rate-limit subject; never trust a client-supplied identity.
- Keep this as an attempt-rate limit, not a simultaneous-connection cap. It does not rate-limit unauthenticated/invalid-token attempts by IP.
- Reuse the existing authenticated Redis dependency and atomic rate-limit primitive; do not introduce a new service or store.

## Consequences

- Authenticated connection churn is bounded consistently across Realtime replicas.
- Redis failure prevents new authenticated handshakes; existing connections and quote delivery are unaffected.
- A future edge/IP control and concurrent-connection cap may still be needed for broader denial-of-service protection.