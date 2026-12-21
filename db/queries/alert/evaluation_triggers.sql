-- name: GetAlertRuleEvaluationState :one
SELECT alert_rule_id, provider_id, rule_revision, last_quote_event_id, last_quote_event_time,
       condition_active, last_triggered_at, updated_at
FROM alert_rule_evaluation_states
WHERE alert_rule_id = sqlc.arg(alert_rule_id)
  AND provider_id = sqlc.arg(provider_id)
FOR UPDATE;

-- name: UpsertAlertRuleEvaluationState :execrows
INSERT INTO alert_rule_evaluation_states (
    alert_rule_id, provider_id, rule_revision, last_quote_event_id, last_quote_event_time,
    condition_active, last_triggered_at, updated_at
)
VALUES (
    sqlc.arg(alert_rule_id), sqlc.arg(provider_id), sqlc.arg(rule_revision), sqlc.arg(last_quote_event_id),
    sqlc.arg(last_quote_event_time), sqlc.arg(condition_active), sqlc.arg(last_triggered_at), sqlc.arg(updated_at)
)
ON CONFLICT (alert_rule_id, provider_id) DO UPDATE
SET rule_revision = EXCLUDED.rule_revision,
    last_quote_event_id = EXCLUDED.last_quote_event_id,
    last_quote_event_time = EXCLUDED.last_quote_event_time,
    condition_active = EXCLUDED.condition_active,
    last_triggered_at = EXCLUDED.last_triggered_at,
    updated_at = EXCLUDED.updated_at
WHERE alert_rule_evaluation_states.rule_revision < EXCLUDED.rule_revision
   OR (alert_rule_evaluation_states.rule_revision = EXCLUDED.rule_revision
       AND alert_rule_evaluation_states.last_quote_event_time < EXCLUDED.last_quote_event_time);

-- name: InsertAlertTrigger :execrows
INSERT INTO alert_triggers (
    trigger_id, notification_id, alert_rule_id, owner_id, asset_id, rule_type, rule_revision,
    quote_currency, provider_id, quote_event_id, condition_window_event_id, threshold, price,
    percent_change, reference_close, reference_close_time, reference_provider_asset_id,
    triggered_at, detected_at, created_at
)
VALUES (
    sqlc.arg(trigger_id), sqlc.arg(notification_id), sqlc.arg(alert_rule_id), sqlc.arg(owner_id),
    sqlc.arg(asset_id), sqlc.arg(rule_type), sqlc.arg(rule_revision), sqlc.arg(quote_currency),
    sqlc.arg(provider_id), sqlc.arg(quote_event_id), sqlc.arg(condition_window_event_id),
    sqlc.arg(threshold)::text::numeric, sqlc.arg(price)::text::numeric,
    sqlc.narg(percent_change)::text::numeric, sqlc.narg(reference_close)::text::numeric,
    sqlc.narg(reference_close_time), sqlc.narg(reference_provider_asset_id),
    sqlc.arg(triggered_at), sqlc.arg(detected_at), sqlc.arg(created_at)
)
ON CONFLICT DO NOTHING;