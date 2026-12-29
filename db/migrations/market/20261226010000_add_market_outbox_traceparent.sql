-- +goose Up
ALTER TABLE market_outbox_events
    ADD COLUMN traceparent text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE market_outbox_events
    DROP COLUMN traceparent;