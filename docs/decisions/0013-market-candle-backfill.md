# ADR 0013: Daily candle persistence and UTC gap backfill

- Status: Accepted — owner approved on 2026-12-17
- Date: 2026-12-16

## Context

CoinLore provides one-asset-at-a-time USD daily candles with a maximum 365-item response and a rolling UTC history limit. Phase 7 needs to persist this data without guessing provider identities or manufacturing missing observations, and it must recover from poll interruptions while respecting the shared provider request budget.

## Decision

- Persist candles under the approved `(provider_id, provider_asset_id)` mapping and preserve that provider identity alongside the canonical asset ID, quote currency, interval, and UTC open/close times.
- Initially request `[UTC day - 364 days, UTC day)`, the supported range for complete daily observations under the adapter's 365-item limit. Continue from an end-exclusive UTC `covered_through` cursor on later days.
- Commit each candle batch and its coverage-cursor advancement in one PostgreSQL transaction. A successful empty response advances the cursor but does not create synthetic candles or zero values.
- Detect missing daily opens between the earliest stored candle and the cursor, bounded to the provider's latest supported window. On a later due poll, ask the provider again from the earliest detected gap; if the provider continues to omit a date, retry that gap at most once per UTC day.
- Process at most ten approved mappings per poll. Record failed fetch/validation attempts for retry after five minutes; after success, schedule the mapping for the next UTC day. Continue to rely on the shared provider request budget and the existing poll leader.
- Allow a later observation from the same provider identity to update a candle only when its processing time is not older than the stored observation. Candle persistence does not create an outbox event in this milestone; the `market.candle.closed.v1` subject remains a reserved contract subject without a payload schema or producer.

## Consequences

- Backfill and daily catch-up are bounded and resumable, and provider corrections can replace older stored candle observations without merging different providers.
- Gaps are inferred only after at least one candle exists for a mapping; data older than the provider's rolling window cannot be fetched again. A permanently omitted date may be requested once per day until provider behavior changes or an explicit policy is added.
- Quote updates remain the only Market Data events currently persisted and relayed; candle event publication remains separate. Retention and metrics are implemented under ADRs 0014 and 0015. An owner-approved temporary BTC mapping was exercised through the live runtime: one quote and 363 daily candles were persisted, and JetStream acknowledged the quote event. Test rows were removed and the provider mapping was restored to pending review.
- The owner approved the 364-day complete-candle window and daily retry policy on 2026-12-17; this ADR does not expand CoinLore's private/local-use approval.