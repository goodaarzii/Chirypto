# ADR 0029: Typed user display and notification preferences

- Status: Accepted — owner approved on 2026-12-20
- Date: 2026-12-20

## Context

`user_preferences` originally stored only a default quote currency. Signed-in clients need explicit, typed display and notification choices that remain consistent across clients without implementing client UI, alert evaluation, or notification delivery in this phase.

## Decision

- Preserve `default_quote_currency` and its `USD` default, and add theme (`system`, `light`, `dark`), compact mode (boolean), notifications enabled (boolean), and notification frequency (`immediate`, `daily`, `never`).
- Default new users to USD, system theme, compact mode disabled, notifications disabled, and immediate frequency. Notifications are opt-in preferences only; no alert evaluation or delivery occurs.
- Enforce enum choices with application validation and PostgreSQL check constraints. Persist all preference fields in the API-owned `app_db`.
- Add `GET` and full-replacement `PUT /api/v1/me/preferences`, deriving the user ID from the authenticated principal. The legacy `/api/v1/users/{user_id}/preferences` route remains compatible: its `PUT` continues to update only quote currency and preserves other stored settings; owner equality remains mandatory.
- Record successful preference updates transactionally in `user_preference_audit_events`, storing only event type, owner ID, and UTC time. Never include preference values in audit records.
- Limit self-service preference requests to 60 per authenticated user per minute with a hashed user ID in the rate-limit key.

## Consequences

- Clients can fetch one durable preference snapshot from `/api/v1/me/preferences` and submit complete typed settings; old clients that update only quote currency do not reset new fields.
- PostgreSQL defaults apply to existing users that do not yet have a `user_preferences` row, avoiding a backfill requirement.
- Notification behavior is intentionally inert until a separate alert/delivery phase adopts these fields.