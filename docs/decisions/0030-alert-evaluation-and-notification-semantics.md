# ADR 0030: Alert evaluation and notification semantics

- Status: Accepted — percentage reference and push deferral selected by the owner on 2026-12-21
- Date: 2026-12-21

## Context

Phase 11 needs deterministic price and percentage-change rules, while quote events are delivered at least once and the Alert Worker must not read API-owned tables. The current Market Data contract supports fresh quote events and provider-attributed UTC daily (`1d`) USD candles; other alert reference intervals and quote currencies are not yet exposed as supported market data.

## Decision

- The Public API owns authoritative alert rules. The Alert Worker owns its rule projection, quote/event deduplication, trigger history, notification outbox, and delivery state. API-visible trigger and notification state is an event-fed projection in `app_db`; neither service reads the other service's tables.
- Alert creation requires a UUIDv4 `Idempotency-Key` scoped to the authenticated owner. The rule stores a digest of the validated create input; a matching retry returns the existing rule without another audit event, while reusing the key with different input returns `409 Conflict`.
- Supported rule types are `price_above`, `price_below`, `percent_up`, and `percent_down`. A rule targets one canonical asset UUID and USD. Thresholds are exact positive decimal strings; percent thresholds are percentage points (for example, `5` means five percent, not `0.05`). Other currencies and intervals are rejected until Market Data supports them.
- Price rules compare a fresh quote's exact decimal price with the threshold (`>` for `price_above`, `<` for `price_below`). A condition window begins on the first eligible quote that satisfies the condition; it does not require a prior quote below/above the threshold. A condition remains latched while subsequent eligible quotes satisfy it and rearms only after an eligible quote makes it false.
- Percentage rules compare a fresh quote with the close of the latest completed UTC `1d` candle for the same canonical asset, USD, and provider. A candle is completed only when `close_time <= quote.event_time`; its age-based `freshness` tag does not disqualify a completed historical reference, but an API stale-cache response, missing reference, future candle, or data from another provider is not used. If multiple provider-asset identities have the same latest close time, no arbitrary reference is selected. Change is `(quote_price / candle_close - 1) * 100`, calculated with decimal-safe arithmetic. `percent_up` is true at or above its positive threshold; `percent_down` is true at or below the negative of its positive threshold. If no qualifying candle is available, the quote is not evaluated for that rule.
- Only `fresh` quote events are evaluated. Provider identity and quote currency are part of quote ordering and reference selection; values from different providers are never combined. A quote with an event time not newer than the last accepted time for its asset/currency/provider is ignored.
- Condition windows and cooldown state are scoped to a rule and provider. A quote from one provider cannot clear or rearm another provider's condition window; trigger records preserve the provider identity used for evaluation.
- Each rule has a cooldown in seconds, defaulting to 300 and bounded to 60–86,400. At most one trigger is created for a contiguous true condition window. A false condition rearms the rule; if the next true window starts before cooldown expires, that window is suppressed rather than queued for later delivery. Updating a rule increments its revision and resets its condition state; deleting a rule disables its projection.
- Rule-change, quote, trigger, and delivery events use the common versioned JSON envelope and stable event IDs. Durable consumers deduplicate by event ID and acknowledge only after their database transaction commits. Trigger creation and notification-outbox insertion are atomic. Worker event publication uses an outbox; API history projections are updated idempotently from those events.
- Notification delivery is represented durably, but the external push adapter remains disabled until an app and provider credentials are configured. Pending notifications are visible as `provider_not_configured` and are not repeatedly retried without an adapter. No credential values are stored in the repository or included in event payloads.

## Consequences

- Percentage alerts are daily-reference USD alerts, not arbitrary rolling-window or intraday calculations. Their results are eventually consistent with stored candle availability and are provider-specific.
- Trigger evaluation is at-least-once at the messaging layer but idempotent at the database layer. Duplicate and out-of-order events cannot create repeated triggers.
- The API's trigger/delivery reads are eventually consistent because they use an event-fed projection. Market ingestion does not wait for notification delivery.
- FCM/APNs sending and end-to-end live provider delivery remain out of scope until the owner provisions an app and secret-managed credentials.