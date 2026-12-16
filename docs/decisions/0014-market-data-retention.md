# ADR 0014: Market Data retention policy

- Status: Accepted — owner selected the retention windows for this milestone
- Date: 2026-12-16

## Context

Phase 7 persists provider-specific daily candles and durable quote outbox events. Without cleanup, both tables can grow indefinitely. Cleanup must not discard data that has not been durably delivered or interfere with candle backfill state.

## Decision

- Retain candle rows for 365 days, measured from each candle's UTC `open_time`.
- Retain successfully published outbox events for 30 days after `published_at`.
- Never remove unpublished outbox events as part of retention; they remain eligible for relay/retry regardless of age.
- Keep `market_candle_backfill_state` rows when candles expire. The provider has a rolling history limit, so old rows are not recoverable beyond its supported range.
- Run a cleanup pass at Market Data startup and every 24 hours while its database is configured, independently of provider polling.
- Limit each pass to 500 candle rows and 500 published outbox rows. Use row locking with `SKIP LOCKED` so concurrent instances can safely make bounded progress without requiring a shared cleanup leader.
- Report per-pass deleted counts and errors. A cleanup failure does not stop provider polling or outbox delivery; the next scheduled pass retries.

## Consequences

- Storage cleanup is incremental and bounded, and repeated or concurrent passes are safe.
- Backfill cursors and undelivered events survive cleanup. Published outbox history is intentionally limited to 30 days.
- The windows are product/data-retention policy and should be reviewed before expanding data licensing or serving public historical queries.