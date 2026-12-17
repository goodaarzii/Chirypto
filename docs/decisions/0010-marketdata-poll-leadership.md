# ADR 0010: Market Data poll leadership

- Status: Accepted — owner approved on 2026-12-17
- Date: 2026-12-16

## Context

The Market Data collector needs to run periodically without multiplying upstream requests when the service has multiple replicas. The market database is already a shared dependency, and the collector must stop when its leadership session is lost. CoinLore has only been approved for private/local use, so enabling external polling must remain an explicit operator action.

## Decision

- Use a PostgreSQL session-level advisory lock with a dedicated, stable key for Market Data poll leadership. The lock requires no schema migration and is held on one checked-out connection for the entire scheduler lifetime.
- Keep the connection alive with bounded health queries. If the session becomes unavailable, cancel the leader context so in-flight provider and persistence work can stop; release the lock on normal shutdown and retry acquisition after leadership loss.
- Keep polling disabled by default. Operators explicitly enable it with `CHIRYPTO_MARKETDATA_POLL_ENABLED=true`; its interval defaults to five minutes and is bounded between one second and 24 hours to stay aligned with the provider's request pacing.
- Run a single bounded scheduler worker under the lock. Continue to rely on quote ordering and the transactional outbox for repeated or partially completed polls; do not claim exactly-once execution.
- Keep provider requests server-side and retain the existing mapping-review gate. New identities remain pending review and are not quoted until explicitly approved.

## Consequences

- Multiple instances coordinate through the Market Data database without introducing a cache, broker, or new table.
- The advisory lock is scoped to a PostgreSQL session; losing that session cancels the local scheduler and releases the lock server-side. The current health-check interval bounds detection delay but cannot make an already-issued external request reversible.
- Polling startup is opt-in and requires a configured Market Data database. The collector continues to support private/local CoinLore use only; this ADR does not approve data display or redistribution.
- The fixed advisory-lock key must remain reserved for this purpose in the Market Data database.