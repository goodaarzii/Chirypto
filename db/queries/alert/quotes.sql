-- name: StoreLatestAlertMarketQuote :execrows
INSERT INTO alert_market_quote_cursors (
    asset_id, quote_currency, provider_id, event_id, event_time, price, received_at, processed_at, freshness
)
VALUES (
    sqlc.arg(asset_id), sqlc.arg(quote_currency), sqlc.arg(provider_id), sqlc.arg(event_id),
    sqlc.arg(event_time), sqlc.arg(price)::text::numeric, sqlc.arg(received_at), sqlc.arg(processed_at),
    sqlc.arg(freshness)
)
ON CONFLICT (asset_id, quote_currency, provider_id) DO UPDATE
SET event_id = EXCLUDED.event_id,
    event_time = EXCLUDED.event_time,
    price = EXCLUDED.price,
    received_at = EXCLUDED.received_at,
    processed_at = EXCLUDED.processed_at,
    freshness = EXCLUDED.freshness
WHERE alert_market_quote_cursors.event_time < EXCLUDED.event_time;

-- name: GetLatestAlertMarketQuoteForProvider :one
SELECT asset_id, quote_currency, provider_id, event_id, event_time, price::text AS price,
       received_at, processed_at, freshness
FROM alert_market_quote_cursors
WHERE asset_id = sqlc.arg(asset_id)
  AND quote_currency = sqlc.arg(quote_currency)
  AND provider_id = sqlc.arg(provider_id);