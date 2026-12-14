# ADR 0004: Initial default quote-currency preference

- Status: Accepted for the initial Phase 5 preference slice
- Date: 2026-12-14

## Context

Phase 5 includes user preferences, while Phase 10 expands preferences with display and notification choices. The first client-facing preference is useful before the market query API exists, but provider-supported quote currencies are not yet established.

## Decision

- Store the user's default quote currency in a separate API-owned `user_preferences` table keyed by `user_id`.
- Return `USD` when no preference row exists; create a row only when the user explicitly updates the setting.
- Accept exactly three ASCII letters, normalize to uppercase, and do not claim that a syntactically valid code is supported by a market-data provider.
- Expose read and update operations only for the authenticated user; enforce matching owner and target IDs in both the application service and SQL queries.
- Defer display and notification preferences to Phase 10, when their semantics can be defined alongside watchlists and client synchronization.

## Consequences

- Existing and newly registered users immediately have a deterministic read result without a registration-flow write or backfill.
- `USD` is a provisional product default consistent with the roadmap's initial proposal; revisit it if product or provider decisions require a different default.
- Rolling back the additive migration drops explicit preference rows; do not roll it back if those values must be retained.