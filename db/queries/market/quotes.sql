-- name: GetMarketOverview :one
WITH canonical_assets AS (
    SELECT asset.id
    FROM assets AS asset
    WHERE EXISTS (
        SELECT 1
        FROM provider_asset_mappings AS mapping
        WHERE mapping.canonical_asset_id = asset.id
          AND mapping.review_status = 'approved'
    )
),
eligible_quotes AS (
    SELECT DISTINCT ON (quote.asset_id) quote.asset_id, quote.event_time
    FROM latest_quotes AS quote
    JOIN canonical_assets AS asset ON asset.id = quote.asset_id
    WHERE quote.quote_currency = sqlc.arg(quote_currency)::text
      AND EXISTS (
          SELECT 1
          FROM provider_asset_mappings AS mapping
          WHERE mapping.canonical_asset_id = quote.asset_id
            AND mapping.provider_id = quote.provider_id
            AND mapping.review_status = 'approved'
      )
    ORDER BY quote.asset_id, quote.event_time DESC, quote.received_at DESC,
             quote.processed_at DESC, quote.provider_id ASC
)
SELECT count(asset.id) AS canonical_asset_count,
       count(quote.asset_id) AS quoted_asset_count,
       count(quote.asset_id) FILTER (
           WHERE quote.event_time >= sqlc.arg(fresh_cutoff)::timestamptz
             AND quote.event_time <= sqlc.arg(future_cutoff)::timestamptz
       ) AS fresh_quote_count,
       count(quote.asset_id) FILTER (
           WHERE quote.event_time < sqlc.arg(fresh_cutoff)::timestamptz
             AND quote.event_time >= sqlc.arg(delayed_cutoff)::timestamptz
       ) AS delayed_quote_count,
       count(quote.asset_id) FILTER (
           WHERE quote.event_time < sqlc.arg(delayed_cutoff)::timestamptz
              OR quote.event_time > sqlc.arg(future_cutoff)::timestamptz
       ) AS stale_quote_count,
       count(asset.id) FILTER (WHERE quote.asset_id IS NULL) AS unquoted_asset_count
FROM canonical_assets AS asset
LEFT JOIN eligible_quotes AS quote ON quote.asset_id = asset.id;

-- name: FindLatestCanonicalMarketQuote :one
SELECT quote.asset_id, quote.quote_currency, quote.price::text AS price, quote.provider_id,
       quote.event_time, quote.received_at, quote.processed_at, quote.freshness
FROM latest_quotes AS quote
WHERE quote.asset_id = sqlc.arg(asset_id)::uuid
  AND quote.quote_currency = sqlc.arg(quote_currency)::text
  AND EXISTS (
      SELECT 1
      FROM provider_asset_mappings AS mapping
      WHERE mapping.canonical_asset_id = quote.asset_id
        AND mapping.provider_id = quote.provider_id
        AND mapping.review_status = 'approved'
  )
ORDER BY quote.event_time DESC, quote.received_at DESC, quote.processed_at DESC, quote.provider_id ASC
LIMIT 1;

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
INSERT INTO market_outbox_events (id, event_type, occurred_at, event_body, traceparent)
VALUES (
    sqlc.arg(id), sqlc.arg(event_type), sqlc.arg(occurred_at), sqlc.arg(event_body)::jsonb, sqlc.arg(traceparent)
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
RETURNING event.id, event.event_type, event.occurred_at, event.event_body, event.traceparent, event.attempts;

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