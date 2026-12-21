-- +goose Up
CREATE TABLE alert_worker_event_inbox (
    event_id uuid PRIMARY KEY,
    subject text NOT NULL,
    body_sha256 bytea NOT NULL,
    processed_at timestamptz NOT NULL,
    CONSTRAINT alert_worker_event_inbox_subject_supported CHECK (
        subject IN ('market.quote.updated.v1', 'app.alert_rule.upserted.v1', 'app.alert_rule.deleted.v1')
    ),
    CONSTRAINT alert_worker_event_inbox_digest_length CHECK (octet_length(body_sha256) = 32),
    CONSTRAINT alert_worker_event_inbox_event_id_present CHECK (event_id <> '00000000-0000-0000-0000-000000000000')
);

CREATE INDEX alert_worker_event_inbox_processed_idx
    ON alert_worker_event_inbox (processed_at, event_id);

-- +goose Down
DROP TABLE alert_worker_event_inbox;