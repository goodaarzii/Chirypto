-- +goose Up
CREATE INDEX market_candles_retention_idx
    ON market_candles (open_time);

CREATE INDEX market_outbox_published_retention_idx
    ON market_outbox_events (published_at)
    WHERE published_at IS NOT NULL;

-- +goose Down
DROP INDEX market_outbox_published_retention_idx;
DROP INDEX market_candles_retention_idx;