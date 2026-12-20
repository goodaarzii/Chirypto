-- name: LockWatchlistOwner :one
SELECT id
FROM users
WHERE id = sqlc.arg(owner_id)
  AND disabled_at IS NULL
FOR UPDATE;

-- name: CountWatchlistsForOwner :one
SELECT count(*)::bigint
FROM watchlists
WHERE owner_id = sqlc.arg(owner_id);

-- name: CreateWatchlist :one
INSERT INTO watchlists (id, owner_id, name, created_at, updated_at)
VALUES (
    sqlc.arg(id),
    sqlc.arg(owner_id),
    sqlc.arg(name),
    sqlc.arg(created_at),
    sqlc.arg(updated_at)
)
RETURNING id, owner_id, name, created_at, updated_at;

-- name: ListWatchlists :many
SELECT
    w.id,
    u.id AS owner_id,
    w.name,
    w.created_at,
    w.updated_at,
    i.asset_id,
    i.position,
    i.added_at
FROM users AS u
LEFT JOIN watchlists AS w ON w.owner_id = u.id
LEFT JOIN watchlist_items AS i ON i.watchlist_id = w.id
WHERE u.id = sqlc.arg(owner_id)
  AND u.disabled_at IS NULL
ORDER BY w.created_at, w.id, i.position, i.asset_id;

-- name: LockWatchlistForOwner :one
SELECT id, owner_id, name, created_at, updated_at
FROM watchlists
WHERE id = sqlc.arg(watchlist_id)
  AND owner_id = sqlc.arg(owner_id)
FOR UPDATE;

-- name: RenameWatchlist :one
UPDATE watchlists
SET name = sqlc.arg(name), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(watchlist_id)
  AND owner_id = sqlc.arg(owner_id)
RETURNING id, owner_id, name, created_at, updated_at;

-- name: DeleteWatchlist :execrows
DELETE FROM watchlists
WHERE id = sqlc.arg(watchlist_id)
  AND owner_id = sqlc.arg(owner_id);

-- name: FindWatchlistItem :one
SELECT watchlist_id, asset_id, position, added_at
FROM watchlist_items
WHERE watchlist_id = sqlc.arg(watchlist_id)
  AND asset_id = sqlc.arg(asset_id);

-- name: CountWatchlistItems :one
SELECT count(*)::bigint
FROM watchlist_items
WHERE watchlist_id = sqlc.arg(watchlist_id);

-- name: CreateWatchlistItem :one
INSERT INTO watchlist_items (watchlist_id, asset_id, position, added_at)
VALUES (
    sqlc.arg(watchlist_id),
    sqlc.arg(asset_id),
    sqlc.arg(position),
    sqlc.arg(added_at)
)
RETURNING watchlist_id, asset_id, position, added_at;

-- name: DeleteWatchlistItem :execrows
DELETE FROM watchlist_items
WHERE watchlist_id = sqlc.arg(watchlist_id)
  AND asset_id = sqlc.arg(asset_id);

-- name: CompactWatchlistItems :exec
WITH ordered_items AS (
    SELECT asset_id, row_number() OVER (ORDER BY position, asset_id) - 1 AS new_position
    FROM watchlist_items
    WHERE watchlist_id = sqlc.arg(watchlist_id)
)
UPDATE watchlist_items AS item
SET position = ordered_items.new_position::integer
FROM ordered_items
WHERE item.watchlist_id = sqlc.arg(watchlist_id)
  AND item.asset_id = ordered_items.asset_id;

-- name: ListWatchlistItems :many
SELECT asset_id, position, added_at
FROM watchlist_items
WHERE watchlist_id = sqlc.arg(watchlist_id)
ORDER BY position, asset_id;

-- name: ReorderWatchlistItems :execrows
UPDATE watchlist_items AS item
SET position = requested.ordinality::integer - 1
FROM unnest(sqlc.arg(asset_ids)::uuid[]) WITH ORDINALITY AS requested(asset_id, ordinality)
WHERE item.watchlist_id = sqlc.arg(watchlist_id)
  AND item.asset_id = requested.asset_id;

-- name: TouchWatchlist :exec
UPDATE watchlists
SET updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(watchlist_id)
  AND owner_id = sqlc.arg(owner_id);

-- name: RecordWatchlistAuditEvent :exec
INSERT INTO watchlist_audit_events (id, owner_id, watchlist_id, event_type, occurred_at)
VALUES (
    sqlc.arg(id),
    sqlc.arg(owner_id),
    sqlc.arg(watchlist_id),
    sqlc.arg(event_type),
    sqlc.arg(occurred_at)
);