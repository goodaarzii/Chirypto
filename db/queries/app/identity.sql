-- name: CreateUser :exec
INSERT INTO users (id, email, password_hash, created_at, updated_at)
VALUES ($1, $2, $3, $4, $4);

-- name: FindUserByEmail :one
SELECT id, email, password_hash, disabled_at
FROM users
WHERE lower(email) = lower($1);

-- name: FindUserProfile :one
SELECT id, email, created_at
FROM users
WHERE id = sqlc.arg(owner_id)
  AND id = sqlc.arg(target_id);

-- name: FindUserPreferences :one
SELECT
    u.id,
    COALESCE(p.default_quote_currency, 'USD') AS default_quote_currency,
    COALESCE(p.theme, 'system') AS theme,
    COALESCE(p.compact_mode, false) AS compact_mode,
    COALESCE(p.notifications_enabled, false) AS notifications_enabled,
    COALESCE(p.notification_frequency, 'immediate') AS notification_frequency,
    COALESCE(p.updated_at, u.updated_at) AS updated_at
FROM users AS u
LEFT JOIN user_preferences AS p ON p.user_id = u.id
WHERE u.id = sqlc.arg(owner_id)
  AND u.id = sqlc.arg(target_id)
  AND u.disabled_at IS NULL;

-- name: UpsertUserPreferences :one
INSERT INTO user_preferences (user_id, default_quote_currency, updated_at)
SELECT u.id, sqlc.arg(default_quote_currency), sqlc.arg(updated_at)
FROM users AS u
WHERE u.id = sqlc.arg(owner_id)
  AND u.id = sqlc.arg(target_id)
  AND u.disabled_at IS NULL
ON CONFLICT (user_id) DO UPDATE
SET default_quote_currency = EXCLUDED.default_quote_currency,
    updated_at = EXCLUDED.updated_at
RETURNING user_id, default_quote_currency, theme, compact_mode, notifications_enabled, notification_frequency, updated_at;

-- name: UpsertUserPreferenceSettings :one
INSERT INTO user_preferences (
    user_id,
    default_quote_currency,
    theme,
    compact_mode,
    notifications_enabled,
    notification_frequency,
    updated_at
)
SELECT
    u.id,
    sqlc.arg(default_quote_currency),
    sqlc.arg(theme),
    sqlc.arg(compact_mode),
    sqlc.arg(notifications_enabled),
    sqlc.arg(notification_frequency),
    sqlc.arg(updated_at)
FROM users AS u
WHERE u.id = sqlc.arg(owner_id)
  AND u.id = sqlc.arg(target_id)
  AND u.disabled_at IS NULL
ON CONFLICT (user_id) DO UPDATE
SET default_quote_currency = EXCLUDED.default_quote_currency,
    theme = EXCLUDED.theme,
    compact_mode = EXCLUDED.compact_mode,
    notifications_enabled = EXCLUDED.notifications_enabled,
    notification_frequency = EXCLUDED.notification_frequency,
    updated_at = EXCLUDED.updated_at
RETURNING user_id, default_quote_currency, theme, compact_mode, notifications_enabled, notification_frequency, updated_at;

-- name: ListActiveSessions :many
SELECT s.id, s.created_at, s.last_used_at, s.expires_at
FROM sessions AS s
JOIN users AS u ON u.id = s.user_id
WHERE s.user_id = sqlc.arg(owner_id)
  AND s.user_id = sqlc.arg(target_id)
  AND s.revoked_at IS NULL
  AND s.expires_at > sqlc.arg(as_of)
  AND u.disabled_at IS NULL
ORDER BY s.created_at DESC, s.id DESC
LIMIT sqlc.arg(page_limit)::integer
OFFSET sqlc.arg(page_offset)::integer;

-- name: CreateSession :exec
INSERT INTO sessions (id, user_id, created_at, last_used_at, expires_at)
VALUES ($1, $2, $3, $3, $4);

-- name: CreateRefreshToken :exec
INSERT INTO refresh_tokens (id, session_id, token_hash, created_at)
VALUES ($1, $2, $3, $4);

-- name: FindRefreshToken :one
SELECT
    rt.id AS refresh_token_id,
    rt.session_id,
    rt.consumed_at,
    rt.idempotency_key_hash,
    rt.derivation_key_id,
    s.user_id,
    s.expires_at,
    s.revoked_at,
    u.disabled_at
FROM refresh_tokens AS rt
JOIN sessions AS s ON s.id = rt.session_id
JOIN users AS u ON u.id = s.user_id
WHERE rt.token_hash = $1;

-- name: LockRefreshToken :one
SELECT
    rt.id AS refresh_token_id,
    rt.session_id,
    rt.consumed_at,
    rt.replaced_by_token_id,
    rt.idempotency_key_hash,
    rt.derivation_key_id,
    s.user_id,
    s.expires_at,
    s.revoked_at,
    u.disabled_at
FROM refresh_tokens AS rt
JOIN sessions AS s ON s.id = rt.session_id
JOIN users AS u ON u.id = s.user_id
WHERE rt.token_hash = $1
FOR UPDATE OF rt, s, u;

-- name: ConsumeRefreshToken :execrows
UPDATE refresh_tokens
SET consumed_at = $3,
    replaced_by_token_id = $2,
    idempotency_key_hash = $4,
    derivation_key_id = $5
WHERE id = $1 AND consumed_at IS NULL;

-- name: FindUnconsumedSuccessorHash :one
SELECT token_hash FROM refresh_tokens WHERE id = $1 AND consumed_at IS NULL;

-- name: UpdateSessionLastUsed :exec
UPDATE sessions SET last_used_at = $2 WHERE id = $1;

-- name: RevokeSession :execrows
UPDATE sessions
SET revoked_at = $3
WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL;

-- name: RevokeSessionFamily :exec
UPDATE sessions SET revoked_at = $2 WHERE id = $1 AND revoked_at IS NULL;

-- name: RecordAuthAuditEvent :exec
INSERT INTO auth_audit_events (event_type, user_id, session_id, occurred_at)
VALUES (
    sqlc.arg(event_type),
    sqlc.narg(user_id)::uuid,
    sqlc.narg(session_id)::uuid,
    sqlc.arg(occurred_at)
);

-- name: RecordUserPreferenceAuditEvent :exec
INSERT INTO user_preference_audit_events (id, owner_id, event_type, occurred_at)
VALUES (
    sqlc.arg(id),
    sqlc.arg(owner_id),
    sqlc.arg(event_type),
    sqlc.arg(occurred_at)
);

-- name: IsSessionActive :one
SELECT EXISTS (
    SELECT 1
    FROM sessions AS s
    JOIN users AS u ON u.id = s.user_id
    WHERE s.id = $1
      AND s.user_id = $2
      AND s.revoked_at IS NULL
      AND s.expires_at > $3
      AND u.disabled_at IS NULL
);