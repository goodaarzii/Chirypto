-- +goose Up
CREATE TABLE alert_history_dead_letters (
    dead_letter_id uuid PRIMARY KEY,
    event_id uuid,
    subject text NOT NULL,
    body_sha256 bytea NOT NULL,
    delivery_count integer NOT NULL,
    failure_code text NOT NULL,
    dead_lettered_at timestamptz NOT NULL,
    CONSTRAINT alert_history_dead_letters_subject_supported CHECK (
        subject IN ('alert.triggered.v1', 'notification.delivery.updated.v1')
    ),
    CONSTRAINT alert_history_dead_letters_digest_length CHECK (octet_length(body_sha256) = 32),
    CONSTRAINT alert_history_dead_letters_delivery_count_positive CHECK (delivery_count > 0),
    CONSTRAINT alert_history_dead_letters_failure_code_supported CHECK (
        failure_code IN ('invalid_event', 'event_identity_conflict', 'projection_failed')
    ),
    CONSTRAINT alert_history_dead_letters_identity_uq UNIQUE (subject, body_sha256)
);

CREATE INDEX alert_history_dead_letters_time_idx ON alert_history_dead_letters (dead_lettered_at, dead_letter_id);

-- +goose Down
DROP TABLE alert_history_dead_letters;