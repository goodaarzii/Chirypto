-- name: UpsertLatestMarketQuote :execrows
INSERT INTO latest_quotes (
    asset_id, quote_currency, provider_id, price, event_time,
    received_at, processed_at, freshness
)
VALUES (
    sqlc.arg(asset_id), sqlc.arg(quote_currency), sqlc.arg(provider_id),
    sqlc.arg(price)::text::numeric, sqlc.arg(event_time), sqlc.arg(received_at),
    sqlc.arg(processed_at), sqlc.arg(freshness)
)
ON CONFLICT (asset_id, quote_currency, provider_id) DO UPDATE
SET price = EXCLUDED.price,
    event_time = EXCLUDED.event_time,
    received_at = EXCLUDED.received_at,
    processed_at = EXCLUDED.processed_at,
    freshness = EXCLUDED.freshness
WHERE latest_quotes.event_time < EXCLUDED.event_time;

-- name: CreateMarketOutboxEvent :exec
INSERT INTO market_outbox_events (id, event_type, occurred_at, event_body)
VALUES (
    sqlc.arg(id), sqlc.arg(event_type), sqlc.arg(occurred_at), sqlc.arg(event_body)::jsonb
);

-- name: ClaimMarketOutboxEvents :many
WITH claimable AS (
    SELECT outbox.id
    FROM market_outbox_events AS outbox
    WHERE outbox.published_at IS NULL
      AND outbox.next_attempt_at <= sqlc.arg(now)
      AND (outbox.lease_expires_at IS NULL OR outbox.lease_expires_at <= sqlc.arg(now))
    ORDER BY outbox.next_attempt_at, outbox.created_at, outbox.id
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE SKIP LOCKED
)
UPDATE market_outbox_events AS event
SET lease_token = sqlc.arg(lease_token),
    lease_expires_at = sqlc.arg(lease_expires_at),
    attempts = event.attempts + 1
FROM claimable
WHERE event.id = claimable.id
RETURNING event.id, event.event_type, event.occurred_at, event.event_body, event.attempts;

-- name: MarkMarketOutboxEventPublished :execrows
UPDATE market_outbox_events
SET published_at = sqlc.arg(published_at),
    lease_token = NULL,
    lease_expires_at = NULL
WHERE id = sqlc.arg(id)
  AND lease_token = sqlc.arg(lease_token)
  AND published_at IS NULL;

-- name: ScheduleMarketOutboxEventRetry :execrows
UPDATE market_outbox_events
SET next_attempt_at = sqlc.arg(next_attempt_at),
    lease_token = NULL,
    lease_expires_at = NULL
WHERE id = sqlc.arg(id)
  AND lease_token = sqlc.arg(lease_token)
  AND published_at IS NULL;

-- name: DeletePublishedMarketOutboxEvents :execrows
WITH expired AS MATERIALIZED (
    SELECT event.id
    FROM market_outbox_events AS event
    WHERE event.published_at IS NOT NULL
      AND event.published_at < sqlc.arg(cutoff)
    ORDER BY event.published_at
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE SKIP LOCKED
)
DELETE FROM market_outbox_events AS event
USING expired
WHERE event.id = expired.id;