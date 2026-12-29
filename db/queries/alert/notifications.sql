-- name: CreateAlertNotificationOutbox :exec
INSERT INTO alert_notification_outbox (
    notification_id, trigger_id, owner_id, status, revision, attempts, next_attempt_at,
    last_attempt_at, last_error_code, created_at, updated_at
)
VALUES (
    sqlc.arg(notification_id), sqlc.arg(trigger_id), sqlc.arg(owner_id), sqlc.arg(status), sqlc.arg(revision),
    0, NULL, NULL, sqlc.arg(last_error_code), sqlc.arg(created_at), sqlc.arg(updated_at)
);

-- name: RecordAlertNotificationDeliveryAttempt :exec
INSERT INTO alert_notification_delivery_attempts (
    id, notification_id, attempt_number, provider, status, error_code, attempted_at
)
VALUES (
    sqlc.arg(id), sqlc.arg(notification_id), sqlc.arg(attempt_number), sqlc.arg(provider),
    sqlc.arg(status), sqlc.arg(error_code), sqlc.arg(attempted_at)
);

-- name: CreateAlertWorkerOutboxEvent :exec
INSERT INTO alert_worker_outbox_events (id, event_type, occurred_at, event_body, traceparent)
VALUES (
    sqlc.arg(id), sqlc.arg(event_type), sqlc.arg(occurred_at), sqlc.arg(event_body)::jsonb, sqlc.arg(traceparent)
);

-- name: ClaimAlertWorkerOutboxEvents :many
WITH claimable AS (
    SELECT outbox.id
    FROM alert_worker_outbox_events AS outbox
    WHERE outbox.published_at IS NULL
      AND outbox.next_attempt_at <= sqlc.arg(now)
      AND (outbox.lease_expires_at IS NULL OR outbox.lease_expires_at <= sqlc.arg(now))
    ORDER BY outbox.next_attempt_at, outbox.created_at, outbox.id
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE SKIP LOCKED
)
UPDATE alert_worker_outbox_events AS event
SET lease_token = sqlc.arg(lease_token),
    lease_expires_at = sqlc.arg(lease_expires_at),
    attempts = event.attempts + 1
FROM claimable
WHERE event.id = claimable.id
RETURNING event.id, event.event_type, event.occurred_at, event.event_body, event.traceparent, event.attempts;

-- name: MarkAlertWorkerOutboxEventPublished :execrows
UPDATE alert_worker_outbox_events
SET published_at = sqlc.arg(published_at), lease_token = NULL, lease_expires_at = NULL
WHERE id = sqlc.arg(id) AND lease_token = sqlc.arg(lease_token) AND published_at IS NULL;

-- name: ScheduleAlertWorkerOutboxEventRetry :execrows
UPDATE alert_worker_outbox_events
SET next_attempt_at = sqlc.arg(next_attempt_at), lease_token = NULL, lease_expires_at = NULL
WHERE id = sqlc.arg(id) AND lease_token = sqlc.arg(lease_token) AND published_at IS NULL;