-- name: RecordAlertHistoryEventInbox :execrows
INSERT INTO alert_history_event_inbox (event_id, subject, body_sha256, processed_at)
VALUES (sqlc.arg(event_id), sqlc.arg(subject), sqlc.arg(body_sha256), sqlc.arg(processed_at))
ON CONFLICT (event_id) DO NOTHING;

-- name: GetAlertHistoryEventInbox :one
SELECT subject, body_sha256
FROM alert_history_event_inbox
WHERE event_id = sqlc.arg(event_id);

-- name: HasAlertRuleForOwner :one
SELECT EXISTS (
    SELECT 1
    FROM alert_rules
    WHERE id = sqlc.arg(alert_rule_id)
      AND owner_id = sqlc.arg(owner_id)
);

-- name: ProjectAlertTrigger :execrows
INSERT INTO alert_trigger_projections (
    trigger_id, notification_id, alert_rule_id, owner_id, asset_id, rule_type, rule_revision,
    quote_currency, provider_id, quote_event_id, condition_window_event_id, threshold, price,
    percent_change, reference_close, reference_close_time, reference_provider_asset_id,
    triggered_at, detected_at, projected_at
)
SELECT
    sqlc.arg(trigger_id), sqlc.arg(notification_id), sqlc.arg(alert_rule_id), sqlc.arg(owner_id),
    sqlc.arg(asset_id), sqlc.arg(rule_type), sqlc.arg(rule_revision), sqlc.arg(quote_currency),
    sqlc.arg(provider_id), sqlc.arg(quote_event_id), sqlc.arg(condition_window_event_id),
    sqlc.arg(threshold)::text::numeric, sqlc.arg(price)::text::numeric,
    sqlc.narg(percent_change)::text::numeric, sqlc.narg(reference_close)::text::numeric,
    sqlc.narg(reference_close_time), sqlc.narg(reference_provider_asset_id),
    sqlc.arg(triggered_at), sqlc.arg(detected_at), sqlc.arg(projected_at)
WHERE EXISTS (
    SELECT 1 FROM alert_rules
    WHERE id = sqlc.arg(alert_rule_id) AND owner_id = sqlc.arg(owner_id)
)
ON CONFLICT DO NOTHING;

-- name: GetAlertTriggerProjection :one
SELECT trigger_id, notification_id, alert_rule_id, owner_id, quote_event_id, condition_window_event_id
FROM alert_trigger_projections
WHERE trigger_id = sqlc.arg(trigger_id);

-- name: GetAlertTriggerProjectionForWindow :one
SELECT trigger_id, notification_id, alert_rule_id, owner_id
FROM alert_trigger_projections
WHERE alert_rule_id = sqlc.arg(alert_rule_id)
  AND provider_id = sqlc.arg(provider_id)
  AND condition_window_event_id = sqlc.arg(condition_window_event_id);

-- name: ProjectAlertNotification :execrows
INSERT INTO alert_notification_projections (
    notification_id, trigger_id, owner_id, status, revision, attempts, last_attempt_at, last_error_code, updated_at
)
SELECT
    sqlc.arg(notification_id), sqlc.arg(trigger_id), sqlc.arg(owner_id), sqlc.arg(status),
    sqlc.arg(revision), sqlc.arg(attempts), sqlc.narg(last_attempt_at), sqlc.narg(last_error_code), sqlc.arg(updated_at)
WHERE EXISTS (SELECT 1 FROM alert_rules WHERE id = sqlc.arg(alert_rule_id) AND owner_id = sqlc.arg(owner_id))
ON CONFLICT (notification_id) DO UPDATE
SET status = EXCLUDED.status,
    revision = EXCLUDED.revision,
    attempts = EXCLUDED.attempts,
    last_attempt_at = EXCLUDED.last_attempt_at,
    last_error_code = EXCLUDED.last_error_code,
    updated_at = EXCLUDED.updated_at
WHERE alert_notification_projections.owner_id = EXCLUDED.owner_id
  AND alert_notification_projections.trigger_id = EXCLUDED.trigger_id
  AND alert_notification_projections.revision < EXCLUDED.revision;

-- name: GetAlertNotificationProjection :one
SELECT notification_id, trigger_id, owner_id, status, revision, attempts, last_attempt_at, last_error_code, updated_at
FROM alert_notification_projections
WHERE notification_id = sqlc.arg(notification_id);

-- name: CountAlertTriggerHistoryForOwner :one
SELECT count(*)::bigint
FROM alert_trigger_projections
WHERE owner_id = sqlc.arg(owner_id)
  AND alert_rule_id = sqlc.arg(alert_rule_id);

-- name: ListAlertTriggerHistoryForOwner :many
SELECT trigger.trigger_id, trigger.notification_id, trigger.alert_rule_id, trigger.owner_id,
       trigger.asset_id, trigger.rule_type, trigger.rule_revision, trigger.quote_currency,
       trigger.provider_id, trigger.quote_event_id, trigger.threshold::text AS threshold,
       trigger.price::text AS price, COALESCE(trigger.percent_change::text, '') AS percent_change,
       COALESCE(trigger.reference_close::text, '') AS reference_close, trigger.reference_close_time,
       trigger.reference_provider_asset_id, trigger.triggered_at, trigger.detected_at,
       COALESCE(notification.status, 'provider_not_configured') AS notification_status,
       COALESCE(notification.revision, 1)::bigint AS notification_revision,
       COALESCE(notification.attempts, 0)::integer AS notification_attempts,
       notification.last_attempt_at, notification.last_error_code,
       COALESCE(notification.updated_at, trigger.detected_at) AS notification_updated_at
FROM alert_trigger_projections AS trigger
LEFT JOIN alert_notification_projections AS notification
  ON notification.notification_id = trigger.notification_id
 AND notification.trigger_id = trigger.trigger_id
 AND notification.owner_id = trigger.owner_id
WHERE trigger.owner_id = sqlc.arg(owner_id)
  AND trigger.alert_rule_id = sqlc.arg(alert_rule_id)
ORDER BY trigger.triggered_at DESC, trigger.trigger_id DESC
LIMIT sqlc.arg(page_size)
OFFSET sqlc.arg(page_offset);

-- name: DeleteExpiredAlertHistoryInboxRows :execrows
WITH expired AS MATERIALIZED (
    SELECT inbox.event_id
    FROM alert_history_event_inbox AS inbox
    WHERE inbox.processed_at < sqlc.arg(cutoff)
    ORDER BY inbox.processed_at, inbox.event_id
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE SKIP LOCKED
)
DELETE FROM alert_history_event_inbox AS inbox
USING expired
WHERE inbox.event_id = expired.event_id;

-- name: RecordAlertHistoryDeadLetter :exec
INSERT INTO alert_history_dead_letters (
    dead_letter_id, event_id, subject, body_sha256, delivery_count, failure_code, dead_lettered_at
)
VALUES (
    sqlc.arg(dead_letter_id), sqlc.narg(event_id), sqlc.arg(subject), sqlc.arg(body_sha256),
    sqlc.arg(delivery_count), sqlc.arg(failure_code), sqlc.arg(dead_lettered_at)
)
ON CONFLICT (subject, body_sha256) DO UPDATE
SET delivery_count = GREATEST(alert_history_dead_letters.delivery_count, EXCLUDED.delivery_count),
    dead_lettered_at = EXCLUDED.dead_lettered_at,
    event_id = COALESCE(alert_history_dead_letters.event_id, EXCLUDED.event_id);

-- name: DeleteExpiredAlertHistoryDeadLetters :execrows
WITH expired AS MATERIALIZED (
    SELECT dead_letter.dead_letter_id
    FROM alert_history_dead_letters AS dead_letter
    WHERE dead_letter.dead_lettered_at < sqlc.arg(cutoff)
    ORDER BY dead_letter.dead_lettered_at, dead_letter.dead_letter_id
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE SKIP LOCKED
)
DELETE FROM alert_history_dead_letters AS dead_letter
USING expired
WHERE dead_letter.dead_letter_id = expired.dead_letter_id;