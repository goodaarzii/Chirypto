-- +goose Up
CREATE TABLE alert_rule_evaluation_states (
    alert_rule_id uuid NOT NULL REFERENCES alert_rule_projections (alert_rule_id) ON DELETE CASCADE,
    provider_id text NOT NULL,
    rule_revision bigint NOT NULL,
    last_quote_event_id uuid NOT NULL,
    last_quote_event_time timestamptz NOT NULL,
    condition_active boolean NOT NULL,
    last_triggered_at timestamptz,
    updated_at timestamptz NOT NULL,
    CONSTRAINT alert_rule_evaluation_states_pk PRIMARY KEY (alert_rule_id, provider_id),
    CONSTRAINT alert_rule_evaluation_states_provider_valid CHECK (provider_id ~ '^[A-Za-z0-9._-]{1,64}$'),
    CONSTRAINT alert_rule_evaluation_states_revision_positive CHECK (rule_revision > 0),
    CONSTRAINT alert_rule_evaluation_states_event_id_present CHECK (last_quote_event_id <> '00000000-0000-0000-0000-000000000000')
);

CREATE TABLE alert_triggers (
    trigger_id uuid PRIMARY KEY,
    notification_id uuid NOT NULL UNIQUE,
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
    created_at timestamptz NOT NULL,
    CONSTRAINT alert_triggers_rule_owner_fk FOREIGN KEY (alert_rule_id, owner_id)
        REFERENCES alert_rule_projections (alert_rule_id, owner_id) ON DELETE CASCADE,
    CONSTRAINT alert_triggers_id_owner_uq UNIQUE (trigger_id, owner_id),
    CONSTRAINT alert_triggers_window_uq UNIQUE (alert_rule_id, provider_id, condition_window_event_id),
    CONSTRAINT alert_triggers_rule_type_supported CHECK (rule_type IN ('price_above', 'price_below', 'percent_up', 'percent_down')),
    CONSTRAINT alert_triggers_currency_supported CHECK (quote_currency = 'USD'),
    CONSTRAINT alert_triggers_provider_valid CHECK (provider_id ~ '^[A-Za-z0-9._-]{1,64}$'),
    CONSTRAINT alert_triggers_revision_positive CHECK (rule_revision > 0),
    CONSTRAINT alert_triggers_threshold_price_positive CHECK (
        threshold > 0 AND threshold <> 'NaN'::numeric AND price > 0 AND price <> 'NaN'::numeric
    ),
    CONSTRAINT alert_triggers_quote_window_match CHECK (quote_event_id = condition_window_event_id),
    CONSTRAINT alert_triggers_reference_shape CHECK (
        (rule_type IN ('price_above', 'price_below') AND percent_change IS NULL AND reference_close IS NULL
            AND reference_close_time IS NULL AND reference_provider_asset_id IS NULL)
        OR
        (rule_type IN ('percent_up', 'percent_down') AND percent_change IS NOT NULL
            AND percent_change <> 'NaN'::numeric AND reference_close > 0
            AND reference_close <> 'NaN'::numeric AND reference_close_time IS NOT NULL
            AND reference_provider_asset_id IS NOT NULL AND length(reference_provider_asset_id) BETWEEN 1 AND 128)
    )
);

CREATE INDEX alert_triggers_owner_rule_time_idx
    ON alert_triggers (owner_id, alert_rule_id, triggered_at DESC, trigger_id DESC);

CREATE INDEX alert_triggers_owner_time_idx
    ON alert_triggers (owner_id, triggered_at DESC, trigger_id DESC);

-- +goose Down
DROP TABLE alert_triggers;
DROP TABLE alert_rule_evaluation_states;