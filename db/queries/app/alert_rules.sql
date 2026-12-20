-- name: LockActiveAlertOwner :one
SELECT id
FROM users
WHERE id = sqlc.arg(owner_id)
  AND disabled_at IS NULL
FOR UPDATE;

-- name: CountActiveAlertRulesForOwner :one
SELECT count(*)::bigint
FROM alert_rules
WHERE owner_id = sqlc.arg(owner_id)
  AND deleted_at IS NULL;

-- name: ListActiveAlertRulesForOwner :many
SELECT id, owner_id, asset_id, rule_type, threshold::text AS threshold, quote_currency,
       cooldown_seconds, revision, created_at, updated_at
FROM alert_rules
WHERE owner_id = sqlc.arg(owner_id)
  AND deleted_at IS NULL
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(page_size)
OFFSET sqlc.arg(page_offset);

-- name: GetActiveAlertRuleForOwner :one
SELECT id, owner_id, asset_id, rule_type, threshold::text AS threshold, quote_currency,
       cooldown_seconds, revision, created_at, updated_at
FROM alert_rules
WHERE id = sqlc.arg(alert_rule_id)
  AND owner_id = sqlc.arg(owner_id)
  AND deleted_at IS NULL
FOR UPDATE;

-- name: GetAlertRuleByIdempotencyKey :one
SELECT id, owner_id, asset_id, rule_type, threshold::text AS threshold, quote_currency,
       cooldown_seconds, revision, created_at, updated_at, create_request_hash
FROM alert_rules
WHERE owner_id = sqlc.arg(owner_id)
  AND create_idempotency_key = sqlc.arg(create_idempotency_key)
FOR UPDATE;

-- name: CreateAlertRule :one
INSERT INTO alert_rules (
    id, owner_id, create_idempotency_key, create_request_hash, asset_id, rule_type, threshold,
    quote_currency, cooldown_seconds, revision, created_at, updated_at
)
VALUES (
    sqlc.arg(id), sqlc.arg(owner_id), sqlc.arg(create_idempotency_key), sqlc.arg(create_request_hash),
    sqlc.arg(asset_id), sqlc.arg(rule_type), sqlc.arg(threshold)::text::numeric,
    'USD', sqlc.arg(cooldown_seconds), 1, sqlc.arg(created_at), sqlc.arg(updated_at)
)
RETURNING id, owner_id, asset_id, rule_type, threshold::text AS threshold, quote_currency,
          cooldown_seconds, revision, created_at, updated_at;

-- name: UpdateAlertRule :one
UPDATE alert_rules
SET rule_type = sqlc.arg(rule_type),
    threshold = sqlc.arg(threshold)::text::numeric,
    cooldown_seconds = sqlc.arg(cooldown_seconds),
    revision = revision + 1,
    updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(alert_rule_id)
  AND owner_id = sqlc.arg(owner_id)
  AND deleted_at IS NULL
RETURNING id, owner_id, asset_id, rule_type, threshold::text AS threshold, quote_currency,
          cooldown_seconds, revision, created_at, updated_at;

-- name: SoftDeleteAlertRule :one
UPDATE alert_rules
SET revision = revision + 1,
    updated_at = sqlc.arg(deleted_at),
    deleted_at = sqlc.arg(deleted_at)
WHERE id = sqlc.arg(alert_rule_id)
  AND owner_id = sqlc.arg(owner_id)
  AND deleted_at IS NULL
RETURNING id, owner_id, asset_id, rule_type, threshold::text AS threshold, quote_currency,
          cooldown_seconds, revision, created_at, updated_at;

-- name: RecordAlertRuleAuditEvent :exec
INSERT INTO alert_rule_audit_events (id, owner_id, alert_rule_id, event_type, occurred_at)
VALUES (
    sqlc.arg(id), sqlc.arg(owner_id), sqlc.arg(alert_rule_id), sqlc.arg(event_type), sqlc.arg(occurred_at)
);