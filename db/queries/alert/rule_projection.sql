-- name: UpsertAlertRuleProjection :execrows
INSERT INTO alert_rule_projections (
    alert_rule_id, owner_id, asset_id, rule_type, threshold, quote_currency, cooldown_seconds,
    revision, created_at, updated_at, deleted_at, last_event_id, projected_at
)
VALUES (
    sqlc.arg(alert_rule_id), sqlc.arg(owner_id), sqlc.arg(asset_id), sqlc.arg(rule_type),
    sqlc.arg(threshold)::text::numeric, sqlc.arg(quote_currency), sqlc.arg(cooldown_seconds),
    sqlc.arg(revision), sqlc.arg(created_at), sqlc.arg(updated_at), NULL,
    sqlc.arg(event_id), sqlc.arg(projected_at)
)
ON CONFLICT (alert_rule_id) DO UPDATE
SET asset_id = EXCLUDED.asset_id,
    rule_type = EXCLUDED.rule_type,
    threshold = EXCLUDED.threshold,
    quote_currency = EXCLUDED.quote_currency,
    cooldown_seconds = EXCLUDED.cooldown_seconds,
    revision = EXCLUDED.revision,
    created_at = EXCLUDED.created_at,
    updated_at = EXCLUDED.updated_at,
    deleted_at = NULL,
    last_event_id = EXCLUDED.last_event_id,
    projected_at = EXCLUDED.projected_at
WHERE alert_rule_projections.owner_id = EXCLUDED.owner_id
  AND alert_rule_projections.deleted_at IS NULL
  AND alert_rule_projections.revision < EXCLUDED.revision;

-- name: TombstoneAlertRuleProjection :execrows
INSERT INTO alert_rule_projections (
    alert_rule_id, owner_id, revision, updated_at, deleted_at, last_event_id, projected_at
)
VALUES (
    sqlc.arg(alert_rule_id), sqlc.arg(owner_id), sqlc.arg(revision), sqlc.arg(deleted_at),
    sqlc.arg(deleted_at), sqlc.arg(event_id), sqlc.arg(projected_at)
)
ON CONFLICT (alert_rule_id) DO UPDATE
SET revision = EXCLUDED.revision,
    updated_at = EXCLUDED.updated_at,
    deleted_at = EXCLUDED.deleted_at,
    last_event_id = EXCLUDED.last_event_id,
    projected_at = EXCLUDED.projected_at
WHERE alert_rule_projections.owner_id = EXCLUDED.owner_id
  AND alert_rule_projections.deleted_at IS NULL
  AND alert_rule_projections.revision < EXCLUDED.revision;

-- name: ListActiveAlertRuleProjectionsForAsset :many
SELECT alert_rule_id, owner_id, asset_id, rule_type, threshold::text AS threshold, quote_currency,
       cooldown_seconds, revision, created_at, updated_at
FROM alert_rule_projections
WHERE asset_id = sqlc.arg(asset_id)
  AND quote_currency = sqlc.arg(quote_currency)
  AND deleted_at IS NULL
ORDER BY alert_rule_id
LIMIT sqlc.arg(max_rules_plus_one)
FOR SHARE;

-- name: GetAlertRuleProjection :one
SELECT alert_rule_id, owner_id, asset_id, rule_type, threshold::text AS threshold, quote_currency,
       cooldown_seconds, revision, created_at, updated_at, deleted_at, last_event_id, projected_at
FROM alert_rule_projections
WHERE alert_rule_id = sqlc.arg(alert_rule_id);

-- name: HasActivePercentAlertRulesForAsset :one
SELECT EXISTS (
    SELECT 1
    FROM alert_rule_projections
    WHERE asset_id = sqlc.arg(asset_id)
      AND quote_currency = sqlc.arg(quote_currency)
      AND rule_type IN ('percent_up', 'percent_down')
      AND deleted_at IS NULL
);