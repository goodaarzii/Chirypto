-- +goose Up
CREATE TABLE market_candles (
    asset_id uuid NOT NULL REFERENCES assets (id) ON DELETE RESTRICT,
    provider_id text NOT NULL,
    provider_asset_id text NOT NULL,
    quote_currency text NOT NULL,
    interval text NOT NULL,
    open_time timestamptz NOT NULL,
    close_time timestamptz NOT NULL,
    open numeric NOT NULL,
    high numeric NOT NULL,
    low numeric NOT NULL,
    close numeric NOT NULL,
    volume numeric NOT NULL,
    received_at timestamptz NOT NULL,
    processed_at timestamptz NOT NULL,
    freshness text NOT NULL,
    PRIMARY KEY (provider_id, provider_asset_id, quote_currency, interval, open_time),
    CONSTRAINT market_candles_mapping_fk FOREIGN KEY (provider_id, provider_asset_id)
        REFERENCES provider_asset_mappings (provider_id, provider_asset_id) ON DELETE RESTRICT,
    CONSTRAINT market_candles_currency_format CHECK (quote_currency ~ '^[A-Z]{3,8}$'),
    CONSTRAINT market_candles_provider_id_format CHECK (provider_id ~ '^[A-Za-z0-9._-]{1,64}$'),
    CONSTRAINT market_candles_provider_asset_id_format CHECK (provider_asset_id ~ '^[A-Za-z0-9._:-]{1,128}$'),
    CONSTRAINT market_candles_interval_format CHECK (interval ~ '^[1-9][0-9]{0,6}[mhdw]$'),
    CONSTRAINT market_candles_positive_prices CHECK (
        open > 0 AND high > 0 AND low > 0 AND close > 0 AND volume >= 0
    ),
    CONSTRAINT market_candles_ohlc_order CHECK (
        high >= open AND high >= close AND high >= low AND low <= open AND low <= close
    ),
    CONSTRAINT market_candles_time_order CHECK (close_time > open_time),
    CONSTRAINT market_candles_freshness_supported CHECK (freshness IN ('fresh', 'delayed', 'stale')),
    CONSTRAINT market_candles_processing_time_order CHECK (processed_at >= received_at)
);

CREATE INDEX market_candles_asset_time_idx
    ON market_candles (asset_id, quote_currency, interval, provider_id, open_time DESC);

CREATE TABLE market_candle_backfill_state (
    provider_id text NOT NULL,
    provider_asset_id text NOT NULL,
    quote_currency text NOT NULL,
    interval text NOT NULL,
    covered_through timestamptz,
    last_attempt_at timestamptz NOT NULL,
    next_attempt_at timestamptz NOT NULL,
    PRIMARY KEY (provider_id, provider_asset_id, quote_currency, interval),
    CONSTRAINT market_candle_backfill_mapping_fk FOREIGN KEY (provider_id, provider_asset_id)
        REFERENCES provider_asset_mappings (provider_id, provider_asset_id) ON DELETE RESTRICT,
    CONSTRAINT market_candle_backfill_currency_format CHECK (quote_currency ~ '^[A-Z]{3,8}$'),
    CONSTRAINT market_candle_backfill_interval_format CHECK (interval ~ '^[1-9][0-9]{0,6}[mhdw]$')
);

CREATE INDEX market_candle_backfill_due_idx
    ON market_candle_backfill_state (provider_id, next_attempt_at, last_attempt_at);

-- +goose Down
DROP TABLE market_candle_backfill_state;
DROP TABLE market_candles;