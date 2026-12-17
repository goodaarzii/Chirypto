-- name: CreateMarketAsset :exec
INSERT INTO assets (id, symbol, name, asset_type, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $5);

-- name: FindMarketAssetByID :one
SELECT id, symbol, name, asset_type, created_at, updated_at
FROM assets
WHERE id = $1;

-- name: FindMarketAssetsBySymbol :many
SELECT id, symbol, name, asset_type, created_at, updated_at
FROM assets
WHERE symbol = $1
ORDER BY id;

-- name: CreateProviderAssetMapping :exec
INSERT INTO provider_asset_mappings (
    provider_id, provider_asset_id, canonical_asset_id, review_status,
    source_symbol, source_name, first_seen_at, last_seen_at, reviewed_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $7, $8);

-- name: FindProviderAssetMapping :one
SELECT provider_id, provider_asset_id, canonical_asset_id, review_status,
       source_symbol, source_name, first_seen_at, last_seen_at, reviewed_at
FROM provider_asset_mappings
WHERE provider_id = $1 AND provider_asset_id = $2;

-- name: CreatePendingMarketProviderMappings :exec
INSERT INTO provider_asset_mappings (
    provider_id, provider_asset_id, canonical_asset_id, review_status,
    source_symbol, source_name, first_seen_at, last_seen_at, reviewed_at
)
SELECT sqlc.arg(provider_id)::text, discovered.provider_asset_id, NULL::uuid, 'pending_review'::text,
       discovered.source_symbol, discovered.source_name, sqlc.arg(seen_at)::timestamptz,
       sqlc.arg(seen_at)::timestamptz, NULL::timestamptz
FROM jsonb_to_recordset(sqlc.arg(mapping_json)::jsonb) AS discovered(provider_asset_id text, source_symbol text, source_name text)
ON CONFLICT (provider_id, provider_asset_id) DO UPDATE
SET last_seen_at = GREATEST(provider_asset_mappings.last_seen_at, EXCLUDED.last_seen_at);

-- name: ListMarketProviderMappings :many
SELECT provider_id, provider_asset_id, canonical_asset_id, review_status,
       source_symbol, source_name, first_seen_at, last_seen_at, reviewed_at
FROM provider_asset_mappings
WHERE provider_id = $1 AND provider_asset_id = ANY($2::text[])
ORDER BY provider_asset_id;

-- name: ReviewProviderAssetMapping :execrows
UPDATE provider_asset_mappings
SET canonical_asset_id = $3,
    review_status = $4,
    reviewed_at = $5
WHERE provider_id = $1 AND provider_asset_id = $2;