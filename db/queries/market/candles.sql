-- name: ListDueMarketCandleBackfills :many
WITH candidates AS MATERIALIZED (
    SELECT m.provider_id, m.provider_asset_id, m.canonical_asset_id,
           m.review_status, m.source_symbol, m.source_name, m.reviewed_at,
           state.covered_through, state.last_attempt_at
    FROM provider_asset_mappings AS m
    LEFT JOIN market_candle_backfill_state AS state
      ON state.provider_id = m.provider_id
     AND state.provider_asset_id = m.provider_asset_id
     AND state.quote_currency = sqlc.arg(quote_currency)
     AND state.interval = sqlc.arg(interval)
    WHERE m.provider_id = sqlc.arg(provider_id)
      AND m.review_status = 'approved'
      AND COALESCE(state.next_attempt_at, '-infinity'::timestamptz) <= sqlc.arg(now)
    ORDER BY state.last_attempt_at NULLS FIRST, m.provider_asset_id
    LIMIT sqlc.arg(batch_size)
)
SELECT candidate.provider_id, candidate.provider_asset_id, candidate.canonical_asset_id,
       candidate.review_status, candidate.source_symbol, candidate.source_name, candidate.reviewed_at,
       candidate.covered_through, (gaps.earliest_gap AT TIME ZONE 'UTC')::timestamptz AS earliest_gap
FROM candidates AS candidate
LEFT JOIN LATERAL (
    SELECT MIN(expected.open_time) AS earliest_gap
    FROM (
        SELECT MIN(existing.open_time AT TIME ZONE 'UTC') AS first_open
        FROM market_candles AS existing
        WHERE existing.provider_id = candidate.provider_id
          AND existing.provider_asset_id = candidate.provider_asset_id
          AND existing.quote_currency = sqlc.arg(quote_currency)
          AND existing.interval = sqlc.arg(interval)
    ) AS first_candle
    CROSS JOIN LATERAL generate_series(
        CASE
            WHEN first_candle.first_open IS NULL THEN NULL
            ELSE GREATEST(first_candle.first_open, candidate.covered_through AT TIME ZONE 'UTC' - INTERVAL '364 days')
        END,
        candidate.covered_through AT TIME ZONE 'UTC' - INTERVAL '1 day',
        INTERVAL '1 day'
    ) AS expected(open_time)
    WHERE NOT EXISTS (
        SELECT 1
        FROM market_candles AS existing
        WHERE existing.provider_id = candidate.provider_id
          AND existing.provider_asset_id = candidate.provider_asset_id
          AND existing.quote_currency = sqlc.arg(quote_currency)
          AND existing.interval = sqlc.arg(interval)
          AND existing.open_time = expected.open_time AT TIME ZONE 'UTC'
    )
) AS gaps ON candidate.covered_through IS NOT NULL
ORDER BY candidate.last_attempt_at NULLS FIRST, candidate.provider_asset_id;

-- name: UpsertMarketCandle :exec
INSERT INTO market_candles (
    asset_id, provider_id, provider_asset_id, quote_currency, interval,
    open_time, close_time, open, high, low, close, volume,
    received_at, processed_at, freshness
)
VALUES (
    sqlc.arg(asset_id), sqlc.arg(provider_id), sqlc.arg(provider_asset_id),
    sqlc.arg(quote_currency), sqlc.arg(interval), sqlc.arg(open_time),
    sqlc.arg(close_time), sqlc.arg(open)::text::numeric, sqlc.arg(high)::text::numeric,
    sqlc.arg(low)::text::numeric, sqlc.arg(close)::text::numeric,
    sqlc.arg(volume)::text::numeric, sqlc.arg(received_at), sqlc.arg(processed_at),
    sqlc.arg(freshness)
)
ON CONFLICT (provider_id, provider_asset_id, quote_currency, interval, open_time) DO UPDATE
SET asset_id = EXCLUDED.asset_id,
    close_time = EXCLUDED.close_time,
    open = EXCLUDED.open,
    high = EXCLUDED.high,
    low = EXCLUDED.low,
    close = EXCLUDED.close,
    volume = EXCLUDED.volume,
    received_at = EXCLUDED.received_at,
    processed_at = EXCLUDED.processed_at,
    freshness = EXCLUDED.freshness
WHERE market_candles.processed_at <= EXCLUDED.processed_at;

-- name: VerifyApprovedMarketCandleMapping :one
SELECT canonical_asset_id
FROM provider_asset_mappings
WHERE provider_id = sqlc.arg(provider_id)
  AND provider_asset_id = sqlc.arg(provider_asset_id)
  AND review_status = 'approved'
FOR SHARE;

-- name: RecordMarketCandleBackfillAttempt :exec
INSERT INTO market_candle_backfill_state (
    provider_id, provider_asset_id, quote_currency, interval,
    covered_through, last_attempt_at, next_attempt_at
)
VALUES (
    sqlc.arg(provider_id), sqlc.arg(provider_asset_id), sqlc.arg(quote_currency),
    sqlc.arg(interval), sqlc.narg(covered_through), sqlc.arg(last_attempt_at),
    sqlc.arg(next_attempt_at)
)
ON CONFLICT (provider_id, provider_asset_id, quote_currency, interval) DO UPDATE
SET covered_through = COALESCE(
        GREATEST(market_candle_backfill_state.covered_through, EXCLUDED.covered_through),
        market_candle_backfill_state.covered_through,
        EXCLUDED.covered_through
    ),
    last_attempt_at = EXCLUDED.last_attempt_at,
    next_attempt_at = EXCLUDED.next_attempt_at;

-- name: DeleteExpiredMarketCandles :execrows
WITH expired AS MATERIALIZED (
    SELECT candle.provider_id, candle.provider_asset_id, candle.quote_currency, candle.interval, candle.open_time
    FROM market_candles AS candle
    WHERE candle.open_time < sqlc.arg(cutoff)
    ORDER BY candle.open_time
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE SKIP LOCKED
)
DELETE FROM market_candles AS candle
USING expired
WHERE candle.provider_id = expired.provider_id
  AND candle.provider_asset_id = expired.provider_asset_id
  AND candle.quote_currency = expired.quote_currency
  AND candle.interval = expired.interval
  AND candle.open_time = expired.open_time;