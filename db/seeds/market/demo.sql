-- Synthetic local-only data for exercising the read-only market API.
-- This does not represent live prices and intentionally does not write outbox events.
BEGIN;

INSERT INTO assets (id, symbol, name, asset_type)
VALUES
    ('d3e0a000-0000-4000-8000-000000000001', 'BTC', 'Bitcoin Sample', 'crypto'),
    ('d3e0a000-0000-4000-8000-000000000002', 'ETH', 'Ethereum Sample', 'crypto'),
    ('d3e0a000-0000-4000-8000-000000000003', 'TEST', 'Demo Token', 'crypto')
ON CONFLICT (id) DO UPDATE
SET symbol = EXCLUDED.symbol,
    name = EXCLUDED.name,
    asset_type = EXCLUDED.asset_type,
    updated_at = now();

INSERT INTO provider_asset_mappings (
    provider_id, provider_asset_id, canonical_asset_id, review_status,
    source_symbol, source_name, first_seen_at, last_seen_at, reviewed_at
)
VALUES
    ('demo.seed.v1', 'btc-demo', 'd3e0a000-0000-4000-8000-000000000001', 'approved', 'BTC', 'Bitcoin Sample', now(), now(), now()),
    ('demo.seed.v1', 'eth-demo', 'd3e0a000-0000-4000-8000-000000000002', 'approved', 'ETH', 'Ethereum Sample', now(), now(), now()),
    ('demo.seed.v1', 'test-demo', 'd3e0a000-0000-4000-8000-000000000003', 'approved', 'TEST', 'Demo Token', now(), now(), now())
ON CONFLICT (provider_id, provider_asset_id) DO UPDATE
SET canonical_asset_id = EXCLUDED.canonical_asset_id,
    review_status = EXCLUDED.review_status,
    source_symbol = EXCLUDED.source_symbol,
    source_name = EXCLUDED.source_name,
    last_seen_at = GREATEST(provider_asset_mappings.last_seen_at, EXCLUDED.last_seen_at),
    reviewed_at = EXCLUDED.reviewed_at;

WITH samples (asset_id, provider_asset_id, base_price, daily_change, base_volume) AS (
    VALUES
        ('d3e0a000-0000-4000-8000-000000000001'::uuid, 'btc-demo'::text, 60000::numeric, 0.005::numeric, 120::numeric),
        ('d3e0a000-0000-4000-8000-000000000002'::uuid, 'eth-demo'::text, 3000::numeric, -0.002::numeric, 850::numeric),
        ('d3e0a000-0000-4000-8000-000000000003'::uuid, 'test-demo'::text, 1::numeric, 0.01::numeric, 25000::numeric)
), sample_time AS (
    SELECT transaction_timestamp() AS sampled_at
)
INSERT INTO latest_quotes (
    asset_id, quote_currency, provider_id, price, event_time,
    received_at, processed_at, freshness
)
SELECT sample.asset_id,
       'USD',
       'demo.seed.v1',
       round(sample.base_price * (1 + sample.daily_change * 30), 8),
       sample_time.sampled_at,
       sample_time.sampled_at,
       sample_time.sampled_at,
       'fresh'
FROM samples AS sample
CROSS JOIN sample_time
ON CONFLICT (asset_id, quote_currency, provider_id) DO UPDATE
SET price = EXCLUDED.price,
    event_time = EXCLUDED.event_time,
    received_at = EXCLUDED.received_at,
    processed_at = EXCLUDED.processed_at,
    freshness = EXCLUDED.freshness;

WITH samples (asset_id, provider_asset_id, base_price, daily_change, base_volume) AS (
    VALUES
        ('d3e0a000-0000-4000-8000-000000000001'::uuid, 'btc-demo'::text, 60000::numeric, 0.005::numeric, 120::numeric),
        ('d3e0a000-0000-4000-8000-000000000002'::uuid, 'eth-demo'::text, 3000::numeric, -0.002::numeric, 850::numeric),
        ('d3e0a000-0000-4000-8000-000000000003'::uuid, 'test-demo'::text, 1::numeric, 0.01::numeric, 25000::numeric)
), bars AS (
    SELECT sample.asset_id,
           sample.provider_asset_id,
           sample.base_price,
           sample.daily_change,
           sample.base_volume,
           day.day_offset,
           (date_trunc('day', transaction_timestamp() AT TIME ZONE 'UTC')
               + (day.day_offset - 31) * interval '1 day') AT TIME ZONE 'UTC' AS open_time
    FROM samples AS sample
    CROSS JOIN generate_series(0, 30) AS day(day_offset)
)
INSERT INTO market_candles (
    asset_id, provider_id, provider_asset_id, quote_currency, interval,
    open_time, close_time, open, high, low, close, volume,
    received_at, processed_at, freshness
)
SELECT bar.asset_id,
       'demo.seed.v1',
       bar.provider_asset_id,
       'USD',
       '1d',
       bar.open_time,
       bar.open_time + interval '1 day',
       prices.open_price,
       round(GREATEST(prices.open_price, prices.close_price) * 1.01, 8),
       round(LEAST(prices.open_price, prices.close_price) * 0.99, 8),
       prices.close_price,
       round(bar.base_volume + bar.day_offset, 8),
       transaction_timestamp(),
       transaction_timestamp(),
       'fresh'
FROM bars AS bar
CROSS JOIN LATERAL (
    SELECT round(bar.base_price * (1 + bar.daily_change * (bar.day_offset - 1)), 8) AS open_price,
           round(bar.base_price * (1 + bar.daily_change * bar.day_offset), 8) AS close_price
) AS prices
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

COMMIT;