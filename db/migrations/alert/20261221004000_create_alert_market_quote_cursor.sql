-- +goose Up
CREATE TABLE alert_market_quote_cursors (
    asset_id uuid NOT NULL,
    quote_currency text NOT NULL,
    provider_id text NOT NULL,
    event_id uuid NOT NULL,
    event_time timestamptz NOT NULL,
    price numeric NOT NULL,
    received_at timestamptz NOT NULL,
    processed_at timestamptz NOT NULL,
    freshness text NOT NULL,
    CONSTRAINT alert_market_quote_cursors_pk PRIMARY KEY (asset_id, quote_currency, provider_id),
    CONSTRAINT alert_market_quote_cursors_currency_supported CHECK (quote_currency = 'USD'),
    CONSTRAINT alert_market_quote_cursors_provider_id_valid CHECK (provider_id ~ '^[A-Za-z0-9._-]{1,64}$'),
    CONSTRAINT alert_market_quote_cursors_event_id_present CHECK (event_id <> '00000000-0000-0000-0000-000000000000'),
    CONSTRAINT alert_market_quote_cursors_price_positive CHECK (price > 0 AND price <> 'NaN'::numeric),
    CONSTRAINT alert_market_quote_cursors_freshness_supported CHECK (freshness IN ('fresh', 'delayed', 'stale')),
    CONSTRAINT alert_market_quote_cursors_processing_order CHECK (processed_at >= received_at)
);

CREATE INDEX alert_market_quote_cursors_processed_idx
    ON alert_market_quote_cursors (processed_at DESC, asset_id, provider_id);

-- +goose Down
DROP TABLE alert_market_quote_cursors;