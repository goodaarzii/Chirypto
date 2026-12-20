# ADR 0028: Durable watchlists and REST snapshot synchronization

- Status: Accepted — owner approved on 2026-12-20
- Date: 2026-12-20

## Context

Signed-in clients need the same saved watchlists across devices. The Public API owns user state in `app_db`, while canonical assets belong to Market Data. The Realtime Gateway currently delivers market quotes; adding per-user watchlist messages would add a separate delivery protocol and durability/recovery concerns.

## Decision

- Persist watchlists, items, and minimal mutation audit records in the API-owned PostgreSQL database.
- Make `GET /api/v1/me/watchlists` the cross-client snapshot source of truth. Clients fetch the latest snapshot after refresh, reconnect, or a mutation; do not add revision polling, WebSocket messages, NATS subjects, or an outbox for watchlist changes.
- Derive the owner from the validated bearer principal. Scope every mutation by owner and watchlist ID, and return the same `404` for missing and other-owner watchlists.
- Store stable canonical asset UUIDs rather than symbols. Validate submitted IDs through the existing Market Data gRPC API and never query Market Data-owned tables.
- Enforce a maximum of 20 watchlists per user and 100 unique assets per watchlist. Serialize writes by locking the active owner row; keep per-list positions unique and contiguous from zero. Watchlist names are trimmed, non-empty, and limited to 64 Unicode code points.
- Make duplicate adds deterministic (`200` with the existing item and unchanged position), missing-item removals idempotent (`204`), and reorders valid only when they contain every current item exactly once.
- Write watchlist audit events transactionally with mutations. Persist only event type, owner/watchlist identifiers, and UTC time; do not persist names, asset IDs, preference values, or sensitive payloads.
- Apply a shared per-user limit of 60 watchlist requests per minute; hash the user ID in the rate-limit key.

## Consequences

- Clients converge on the latest durable state when they fetch the REST snapshot; changes are not delivered immediately to another connected client.
- Owner-row locking protects user/list caps across concurrent API writes, while database uniqueness and position constraints protect item invariants.
- Audit insertion failure rolls back the associated watchlist mutation. Audit records are API-internal and are not exposed through REST.
- Alert evaluation, notification delivery, client UI, and watchlist broadcasts remain out of scope.