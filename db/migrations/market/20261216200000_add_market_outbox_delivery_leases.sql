-- +goose Up
DROP INDEX market_outbox_pending_idx;

ALTER TABLE market_outbox_events
    ADD COLUMN attempts integer NOT NULL DEFAULT 0,
    ADD COLUMN next_attempt_at timestamptz NOT NULL DEFAULT now(),
    ADD COLUMN lease_token uuid,
    ADD COLUMN lease_expires_at timestamptz,
    ADD CONSTRAINT market_outbox_attempts_nonnegative CHECK (attempts >= 0),
    ADD CONSTRAINT market_outbox_lease_fields_paired CHECK ((lease_token IS NULL) = (lease_expires_at IS NULL)),
    ADD CONSTRAINT market_outbox_event_body_size CHECK (octet_length(event_body::text) <= 65536);

CREATE INDEX market_outbox_ready_idx
    ON market_outbox_events (next_attempt_at, created_at, id)
    WHERE published_at IS NULL;

-- +goose Down
DROP INDEX market_outbox_ready_idx;

ALTER TABLE market_outbox_events
    DROP CONSTRAINT market_outbox_event_body_size,
    DROP CONSTRAINT market_outbox_lease_fields_paired,
    DROP CONSTRAINT market_outbox_attempts_nonnegative,
    DROP COLUMN lease_expires_at,
    DROP COLUMN lease_token,
    DROP COLUMN next_attempt_at,
    DROP COLUMN attempts;

CREATE INDEX market_outbox_pending_idx
    ON market_outbox_events (created_at, id)
    WHERE published_at IS NULL;