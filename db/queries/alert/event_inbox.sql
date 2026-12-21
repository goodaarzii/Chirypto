-- name: RecordAlertWorkerEventInbox :execrows
INSERT INTO alert_worker_event_inbox (event_id, subject, body_sha256, processed_at)
VALUES (sqlc.arg(event_id), sqlc.arg(subject), sqlc.arg(body_sha256), sqlc.arg(processed_at))
ON CONFLICT (event_id) DO NOTHING;

-- name: GetAlertWorkerEventInbox :one
SELECT subject, body_sha256
FROM alert_worker_event_inbox
WHERE event_id = sqlc.arg(event_id);

-- name: DeleteExpiredAlertWorkerInboxRows :execrows
WITH expired AS MATERIALIZED (
    SELECT inbox.event_id
    FROM alert_worker_event_inbox AS inbox
    WHERE inbox.processed_at < sqlc.arg(cutoff)
    ORDER BY inbox.processed_at, inbox.event_id
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE SKIP LOCKED
)
DELETE FROM alert_worker_event_inbox AS inbox
USING expired
WHERE inbox.event_id = expired.event_id;

-- name: RecordAlertWorkerDeadLetter :exec
INSERT INTO alert_worker_dead_letters (
    dead_letter_id, event_id, subject, body_sha256, delivery_count, failure_code, dead_lettered_at
)
VALUES (
    sqlc.arg(dead_letter_id), sqlc.narg(event_id), sqlc.arg(subject), sqlc.arg(body_sha256),
    sqlc.arg(delivery_count), sqlc.arg(failure_code), sqlc.arg(dead_lettered_at)
)
ON CONFLICT (subject, body_sha256) DO UPDATE
SET delivery_count = GREATEST(alert_worker_dead_letters.delivery_count, EXCLUDED.delivery_count),
    dead_lettered_at = EXCLUDED.dead_lettered_at,
    event_id = COALESCE(alert_worker_dead_letters.event_id, EXCLUDED.event_id);

-- name: DeleteExpiredAlertWorkerDeadLetters :execrows
WITH expired AS MATERIALIZED (
    SELECT dead_letter.dead_letter_id
    FROM alert_worker_dead_letters AS dead_letter
    WHERE dead_letter.dead_lettered_at < sqlc.arg(cutoff)
    ORDER BY dead_letter.dead_lettered_at, dead_letter.dead_letter_id
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE SKIP LOCKED
)
DELETE FROM alert_worker_dead_letters AS dead_letter
USING expired
WHERE dead_letter.dead_letter_id = expired.dead_letter_id;