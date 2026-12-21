-- +goose Up
CREATE TABLE alert_worker_dead_letters (
    dead_letter_id uuid PRIMARY KEY,
    event_id uuid,
    subject text NOT NULL,
    body_sha256 bytea NOT NULL,
    delivery_count integer NOT NULL,
    failure_code text NOT NULL,
    dead_lettered_at timestamptz NOT NULL,
    CONSTRAINT alert_worker_dead_letters_subject_supported CHECK (
        subject IN ('market.quote.updated.v1', 'app.alert_rule.upserted.v1', 'app.alert_rule.deleted.v1')
    ),
    CONSTRAINT alert_worker_dead_letters_digest_length CHECK (octet_length(body_sha256) = 32),
    CONSTRAINT alert_worker_dead_letters_delivery_count_positive CHECK (delivery_count > 0),
    CONSTRAINT alert_worker_dead_letters_failure_code_supported CHECK (
        failure_code IN ('invalid_event', 'event_identity_conflict', 'processing_failed')
    ),
    CONSTRAINT alert_worker_dead_letters_identity_uq UNIQUE (subject, body_sha256)
);

CREATE INDEX alert_worker_dead_letters_time_idx ON alert_worker_dead_letters (dead_lettered_at, dead_letter_id);

-- +goose Down
DROP TABLE alert_worker_dead_letters;