-- name: CreateAlertRuleOutboxEvent :exec
INSERT INTO alert_rule_outbox_events (id, event_type, occurred_at, event_body, traceparent)
VALUES (
    sqlc.arg(id), sqlc.arg(event_type), sqlc.arg(occurred_at), sqlc.arg(event_body)::jsonb, sqlc.arg(traceparent)
);

-- name: ClaimAlertRuleOutboxEvents :many
WITH claimable AS (
    SELECT outbox.id
    FROM alert_rule_outbox_events AS outbox
    WHERE outbox.published_at IS NULL
      AND outbox.next_attempt_at <= sqlc.arg(now)
      AND (outbox.lease_expires_at IS NULL OR outbox.lease_expires_at <= sqlc.arg(now))
    ORDER BY outbox.next_attempt_at, outbox.created_at, outbox.id
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE SKIP LOCKED
)
UPDATE alert_rule_outbox_events AS event
SET lease_token = sqlc.arg(lease_token),
    lease_expires_at = sqlc.arg(lease_expires_at),
    attempts = event.attempts + 1
FROM claimable
WHERE event.id = claimable.id
RETURNING event.id, event.event_type, event.occurred_at, event.event_body, event.traceparent, event.attempts;

-- name: MarkAlertRuleOutboxEventPublished :execrows
UPDATE alert_rule_outbox_events
SET published_at = sqlc.arg(published_at),
    lease_token = NULL,
    lease_expires_at = NULL
WHERE id = sqlc.arg(id)
  AND lease_token = sqlc.arg(lease_token)
  AND published_at IS NULL;

-- name: ScheduleAlertRuleOutboxEventRetry :execrows
UPDATE alert_rule_outbox_events
SET next_attempt_at = sqlc.arg(next_attempt_at),
    lease_token = NULL,
    lease_expires_at = NULL
WHERE id = sqlc.arg(id)
  AND lease_token = sqlc.arg(lease_token)
  AND published_at IS NULL;