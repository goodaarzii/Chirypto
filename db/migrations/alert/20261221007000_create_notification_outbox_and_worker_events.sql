-- +goose Up
CREATE TABLE alert_notification_outbox (
    notification_id uuid PRIMARY KEY,
    trigger_id uuid NOT NULL UNIQUE,
    owner_id uuid NOT NULL,
    status text NOT NULL,
    revision bigint NOT NULL,
    attempts integer NOT NULL DEFAULT 0,
    next_attempt_at timestamptz,
    last_attempt_at timestamptz,
    last_error_code text,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT alert_notification_outbox_trigger_owner_fk FOREIGN KEY (trigger_id, owner_id)
        REFERENCES alert_triggers (trigger_id, owner_id) ON DELETE CASCADE,
    CONSTRAINT alert_notification_outbox_status_supported CHECK (
        status IN ('provider_not_configured', 'pending', 'retrying', 'delivered', 'failed', 'dead_letter')
    ),
    CONSTRAINT alert_notification_outbox_attempts_nonnegative CHECK (attempts >= 0),
    CONSTRAINT alert_notification_outbox_revision_positive CHECK (revision > 0),
    CONSTRAINT alert_notification_outbox_error_code_supported CHECK (
        last_error_code IS NULL OR last_error_code IN (
            'provider_not_configured', 'provider_timeout', 'provider_unavailable',
            'provider_rejected', 'invalid_recipient', 'max_attempts'
        )
    ),
    CONSTRAINT alert_notification_outbox_timestamp_order CHECK (updated_at >= created_at),
    CONSTRAINT alert_notification_outbox_unconfigured_state CHECK (
        status <> 'provider_not_configured' OR (attempts = 0 AND next_attempt_at IS NULL AND last_attempt_at IS NULL)
    )
);

CREATE TABLE alert_notification_delivery_attempts (
    id uuid PRIMARY KEY,
    notification_id uuid NOT NULL REFERENCES alert_notification_outbox (notification_id) ON DELETE CASCADE,
    attempt_number integer NOT NULL,
    provider text NOT NULL,
    status text NOT NULL,
    error_code text,
    attempted_at timestamptz NOT NULL,
    CONSTRAINT alert_notification_attempt_number_positive CHECK (attempt_number > 0),
    CONSTRAINT alert_notification_attempt_status_supported CHECK (status IN ('delivered', 'retrying', 'failed')),
    CONSTRAINT alert_notification_attempt_provider_valid CHECK (length(provider) BETWEEN 1 AND 32),
    CONSTRAINT alert_notification_attempt_error_code_supported CHECK (
        error_code IS NULL OR error_code IN (
            'provider_timeout', 'provider_unavailable', 'provider_rejected', 'invalid_recipient', 'max_attempts'
        )
    ),
    CONSTRAINT alert_notification_attempt_number_uq UNIQUE (notification_id, attempt_number)
);

CREATE TABLE alert_worker_outbox_events (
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
    CONSTRAINT alert_worker_outbox_type_supported CHECK (event_type IN ('alert.triggered.v1', 'notification.delivery.updated.v1')),
    CONSTRAINT alert_worker_outbox_body_object CHECK (jsonb_typeof(event_body) = 'object'),
    CONSTRAINT alert_worker_outbox_body_id_matches CHECK (event_body ->> 'event_id' = id::text),
    CONSTRAINT alert_worker_outbox_body_type_matches CHECK (event_body ->> 'event_type' = event_type),
    CONSTRAINT alert_worker_outbox_attempts_nonnegative CHECK (attempts >= 0),
    CONSTRAINT alert_worker_outbox_lease_fields_paired CHECK ((lease_token IS NULL) = (lease_expires_at IS NULL)),
    CONSTRAINT alert_worker_outbox_body_size CHECK (octet_length(event_body::text) <= 65536)
);

CREATE INDEX alert_worker_outbox_ready_idx
    ON alert_worker_outbox_events (next_attempt_at, created_at, id)
    WHERE published_at IS NULL;

-- +goose Down
DROP TABLE alert_worker_outbox_events;
DROP TABLE alert_notification_delivery_attempts;
DROP TABLE alert_notification_outbox;