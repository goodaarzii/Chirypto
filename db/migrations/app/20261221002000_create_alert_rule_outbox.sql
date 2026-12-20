-- +goose Up
CREATE TABLE alert_rule_outbox_events (
    id uuid PRIMARY KEY,
    event_type text NOT NULL,
    occurred_at timestamptz NOT NULL,
    event_body jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    published_at timestamptz,
    attempts integer NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    lease_token uuid,
    lease_expires_at timestamptz,
    CONSTRAINT alert_rule_outbox_type_supported CHECK (event_type IN ('app.alert_rule.upserted.v1', 'app.alert_rule.deleted.v1')),
    CONSTRAINT alert_rule_outbox_body_object CHECK (jsonb_typeof(event_body) = 'object'),
    CONSTRAINT alert_rule_outbox_body_id_matches CHECK (event_body ->> 'event_id' = id::text),
    CONSTRAINT alert_rule_outbox_body_type_matches CHECK (event_body ->> 'event_type' = event_type),
    CONSTRAINT alert_rule_outbox_attempts_nonnegative CHECK (attempts >= 0),
    CONSTRAINT alert_rule_outbox_lease_fields_paired CHECK ((lease_token IS NULL) = (lease_expires_at IS NULL)),
    CONSTRAINT alert_rule_outbox_event_body_size CHECK (octet_length(event_body::text) <= 65536)
);

CREATE INDEX alert_rule_outbox_ready_idx
    ON alert_rule_outbox_events (next_attempt_at, created_at, id)
    WHERE published_at IS NULL;

-- +goose Down
DROP TABLE alert_rule_outbox_events;