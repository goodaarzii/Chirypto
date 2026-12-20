-- +goose Up
CREATE TABLE alert_rules (
    id uuid PRIMARY KEY,
    owner_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    create_idempotency_key uuid NOT NULL,
    create_request_hash bytea NOT NULL,
    asset_id uuid NOT NULL,
    rule_type text NOT NULL,
    threshold numeric NOT NULL,
    quote_currency text NOT NULL DEFAULT 'USD',
    cooldown_seconds integer NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    deleted_at timestamptz,
    CONSTRAINT alert_rules_type_supported CHECK (rule_type IN ('price_above', 'price_below', 'percent_up', 'percent_down')),
    CONSTRAINT alert_rules_threshold_positive CHECK (threshold > 0 AND threshold <> 'NaN'::numeric),
    CONSTRAINT alert_rules_currency_supported CHECK (quote_currency = 'USD'),
    CONSTRAINT alert_rules_cooldown_range CHECK (cooldown_seconds BETWEEN 60 AND 86400),
    CONSTRAINT alert_rules_revision_positive CHECK (revision > 0),
    CONSTRAINT alert_rules_timestamp_order CHECK (updated_at >= created_at),
    CONSTRAINT alert_rules_deleted_at_order CHECK (deleted_at IS NULL OR deleted_at >= created_at),
    CONSTRAINT alert_rules_request_hash_length CHECK (octet_length(create_request_hash) = 32),
    CONSTRAINT alert_rules_id_owner_uq UNIQUE (id, owner_id),
    CONSTRAINT alert_rules_owner_idempotency_uq UNIQUE (owner_id, create_idempotency_key)
);

CREATE INDEX alert_rules_owner_created_idx ON alert_rules (owner_id, created_at DESC, id DESC)
    WHERE deleted_at IS NULL;

CREATE TABLE alert_rule_audit_events (
    id uuid PRIMARY KEY,
    owner_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    alert_rule_id uuid NOT NULL,
    event_type text NOT NULL,
    occurred_at timestamptz NOT NULL,
    CONSTRAINT alert_rule_audit_events_rule_owner_fk FOREIGN KEY (alert_rule_id, owner_id)
        REFERENCES alert_rules (id, owner_id) ON DELETE CASCADE,
    CONSTRAINT alert_rule_audit_events_type_supported CHECK (
        event_type IN ('alert_rule_created', 'alert_rule_updated', 'alert_rule_deleted')
    )
);

-- +goose Down
DROP TABLE alert_rule_audit_events;
DROP TABLE alert_rules;