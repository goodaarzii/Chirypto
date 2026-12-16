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