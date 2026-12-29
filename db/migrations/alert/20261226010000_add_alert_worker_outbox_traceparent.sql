-- +goose Up
ALTER TABLE alert_worker_outbox_events
    ADD COLUMN traceparent text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE alert_worker_outbox_events
    DROP COLUMN traceparent;