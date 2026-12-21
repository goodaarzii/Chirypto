-- +goose Up
CREATE TABLE alert_history_event_inbox (
    event_id uuid PRIMARY KEY,
    subject text NOT NULL,
    body_sha256 bytea NOT NULL,
    processed_at timestamptz NOT NULL,
    CONSTRAINT alert_history_event_inbox_subject_supported CHECK (
        subject IN ('alert.triggered.v1', 'notification.delivery.updated.v1')
    ),
    CONSTRAINT alert_history_event_inbox_digest_length CHECK (octet_length(body_sha256) = 32),
    CONSTRAINT alert_history_event_inbox_event_id_present CHECK (event_id <> '00000000-0000-0000-0000-000000000000')
);

CREATE INDEX alert_history_event_inbox_processed_idx
    ON alert_history_event_inbox (processed_at, event_id);

CREATE TABLE alert_trigger_projections (
    trigger_id uuid PRIMARY KEY,
    notification_id uuid NOT NULL,
    alert_rule_id uuid NOT NULL,
    owner_id uuid NOT NULL,
    asset_id uuid NOT NULL,
    rule_type text NOT NULL,
    rule_revision bigint NOT NULL,
    quote_currency text NOT NULL,
    provider_id text NOT NULL,
    quote_event_id uuid NOT NULL,
    condition_window_event_id uuid NOT NULL,
    threshold numeric NOT NULL,
    price numeric NOT NULL,
    percent_change numeric,
    reference_close numeric,
    reference_close_time timestamptz,
    reference_provider_asset_id text,
    triggered_at timestamptz NOT NULL,
    detected_at timestamptz NOT NULL,
    projected_at timestamptz NOT NULL,
    CONSTRAINT alert_trigger_projections_rule_owner_fk FOREIGN KEY (alert_rule_id, owner_id)
        REFERENCES alert_rules (id, owner_id) ON DELETE CASCADE,
    CONSTRAINT alert_trigger_projections_window_uq UNIQUE (alert_rule_id, provider_id, condition_window_event_id),
    CONSTRAINT alert_trigger_projections_notification_uq UNIQUE (notification_id),
    CONSTRAINT alert_trigger_projections_rule_type_supported CHECK (
        rule_type IN ('price_above', 'price_below', 'percent_up', 'percent_down')
    ),
    CONSTRAINT alert_trigger_projections_currency_supported CHECK (quote_currency = 'USD'),
    CONSTRAINT alert_trigger_projections_provider_valid CHECK (provider_id ~ '^[A-Za-z0-9._-]{1,64}$'),
    CONSTRAINT alert_trigger_projections_revision_positive CHECK (rule_revision > 0),
    CONSTRAINT alert_trigger_projections_price_positive CHECK (
        threshold > 0 AND threshold <> 'NaN'::numeric AND price > 0 AND price <> 'NaN'::numeric
    ),
    CONSTRAINT alert_trigger_projections_window_id_match CHECK (quote_event_id = condition_window_event_id),
    CONSTRAINT alert_trigger_projections_reference_shape CHECK (
        (rule_type IN ('price_above', 'price_below') AND percent_change IS NULL AND reference_close IS NULL
            AND reference_close_time IS NULL AND reference_provider_asset_id IS NULL)
        OR
        (rule_type IN ('percent_up', 'percent_down') AND percent_change IS NOT NULL
            AND percent_change <> 'NaN'::numeric AND reference_close > 0
            AND reference_close <> 'NaN'::numeric AND reference_close_time IS NOT NULL
            AND reference_provider_asset_id IS NOT NULL AND length(reference_provider_asset_id) BETWEEN 1 AND 128)
    )
);

CREATE INDEX alert_trigger_projections_owner_rule_time_idx
    ON alert_trigger_projections (owner_id, alert_rule_id, triggered_at DESC, trigger_id DESC);

CREATE TABLE alert_notification_projections (
    notification_id uuid PRIMARY KEY,
    trigger_id uuid NOT NULL UNIQUE,
    owner_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    status text NOT NULL,
    revision bigint NOT NULL,
    attempts integer NOT NULL DEFAULT 0,
    last_attempt_at timestamptz,
    last_error_code text,
    updated_at timestamptz NOT NULL,
    CONSTRAINT alert_notification_projections_status_supported CHECK (
        status IN ('provider_not_configured', 'pending', 'retrying', 'delivered', 'failed', 'dead_letter')
    ),
    CONSTRAINT alert_notification_projections_attempts_nonnegative CHECK (attempts >= 0),
    CONSTRAINT alert_notification_projections_revision_positive CHECK (revision > 0),
    CONSTRAINT alert_notification_projections_error_code_supported CHECK (
        last_error_code IS NULL OR last_error_code IN (
            'provider_not_configured', 'provider_timeout', 'provider_unavailable',
            'provider_rejected', 'invalid_recipient', 'max_attempts'
        )
    )
);

-- +goose Down
DROP TABLE alert_notification_projections;
DROP TABLE alert_trigger_projections;
DROP TABLE alert_history_event_inbox;