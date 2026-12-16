-- +goose Up
CREATE TABLE latest_quotes (
    asset_id uuid NOT NULL REFERENCES assets (id) ON DELETE RESTRICT,
    quote_currency text NOT NULL,
    provider_id text NOT NULL,
    price numeric NOT NULL,
    event_time timestamptz NOT NULL,
    received_at timestamptz NOT NULL,
    processed_at timestamptz NOT NULL,
    freshness text NOT NULL,
    PRIMARY KEY (asset_id, quote_currency, provider_id),
    CONSTRAINT latest_quotes_currency_format CHECK (quote_currency ~ '^[A-Z]{3,8}$'),
    CONSTRAINT latest_quotes_provider_id_format CHECK (provider_id ~ '^[A-Za-z0-9._-]{1,64}$'),
    CONSTRAINT latest_quotes_price_positive CHECK (price > 0),
    CONSTRAINT latest_quotes_freshness_supported CHECK (freshness IN ('fresh', 'delayed', 'stale')),
    CONSTRAINT latest_quotes_processing_time_order CHECK (processed_at >= received_at)
);

CREATE TABLE market_outbox_events (
    id uuid PRIMARY KEY,
    event_type text NOT NULL,
    occurred_at timestamptz NOT NULL,
    event_body jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    published_at timestamptz,
    CONSTRAINT market_outbox_event_type_supported CHECK (event_type = 'market.quote.updated.v1'),
    CONSTRAINT market_outbox_event_body_object CHECK (jsonb_typeof(event_body) = 'object'),
    CONSTRAINT market_outbox_event_body_id_matches CHECK (event_body ->> 'event_id' = id::text),
    CONSTRAINT market_outbox_event_body_type_matches CHECK (event_body ->> 'event_type' = event_type)
);

CREATE INDEX market_outbox_pending_idx
    ON market_outbox_events (created_at, id)
    WHERE published_at IS NULL;

-- +goose Down
DROP TABLE market_outbox_events;
DROP TABLE latest_quotes;