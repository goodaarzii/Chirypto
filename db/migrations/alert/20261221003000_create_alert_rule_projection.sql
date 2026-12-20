-- +goose Up
CREATE TABLE alert_rule_projections (
    alert_rule_id uuid PRIMARY KEY,
    owner_id uuid NOT NULL,
    asset_id uuid,
    rule_type text,
    threshold numeric,
    quote_currency text,
    cooldown_seconds integer,
    revision bigint NOT NULL,
    created_at timestamptz,
    updated_at timestamptz NOT NULL,
    deleted_at timestamptz,
    last_event_id uuid NOT NULL,
    projected_at timestamptz NOT NULL,
    CONSTRAINT alert_rule_projections_rule_owner_uq UNIQUE (alert_rule_id, owner_id),
    CONSTRAINT alert_rule_projections_revision_positive CHECK (revision > 0),
    CONSTRAINT alert_rule_projections_projection_time CHECK (projected_at >= updated_at),
    CONSTRAINT alert_rule_projections_active_fields CHECK (
        deleted_at IS NOT NULL OR (
            asset_id IS NOT NULL
            AND rule_type IS NOT NULL
            AND rule_type IN ('price_above', 'price_below', 'percent_up', 'percent_down')
            AND threshold IS NOT NULL
            AND threshold > 0
            AND threshold <> 'NaN'::numeric
            AND quote_currency IS NOT NULL
            AND quote_currency = 'USD'
            AND cooldown_seconds IS NOT NULL
            AND cooldown_seconds BETWEEN 60 AND 86400
            AND created_at IS NOT NULL
            AND updated_at >= created_at
        )
    ),
    CONSTRAINT alert_rule_projections_deleted_at_order CHECK (
        deleted_at IS NULL OR (deleted_at = updated_at AND (created_at IS NULL OR deleted_at >= created_at))
    )
);

CREATE INDEX alert_rule_projections_active_asset_idx
    ON alert_rule_projections (asset_id, quote_currency, alert_rule_id)
    WHERE deleted_at IS NULL;

-- +goose Down
DROP TABLE alert_rule_projections;