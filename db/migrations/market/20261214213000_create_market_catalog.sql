-- +goose Up
CREATE TABLE assets (
    id uuid PRIMARY KEY,
    symbol text NOT NULL,
    name text NOT NULL,
    asset_type text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT assets_symbol_format CHECK (symbol ~ '^[A-Z0-9._-]{1,16}$'),
    CONSTRAINT assets_name_length CHECK (octet_length(name) BETWEEN 1 AND 128),
    CONSTRAINT assets_name_trimmed CHECK (name = btrim(name)),
    CONSTRAINT assets_type_supported CHECK (asset_type = 'crypto')
);

CREATE INDEX assets_symbol_idx ON assets (symbol, id);

CREATE TABLE provider_asset_mappings (
    provider_id text NOT NULL,
    provider_asset_id text NOT NULL,
    canonical_asset_id uuid REFERENCES assets (id) ON DELETE RESTRICT,
    review_status text NOT NULL,
    source_symbol text NOT NULL,
    source_name text NOT NULL,
    first_seen_at timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    reviewed_at timestamptz,
    PRIMARY KEY (provider_id, provider_asset_id),
    CONSTRAINT provider_asset_mappings_provider_id_format CHECK (provider_id ~ '^[A-Za-z0-9._-]{1,64}$'),
    CONSTRAINT provider_asset_mappings_provider_asset_id_format CHECK (provider_asset_id ~ '^[A-Za-z0-9._:-]{1,128}$'),
    CONSTRAINT provider_asset_mappings_status_supported CHECK (review_status IN ('pending_review', 'approved', 'rejected')),
    CONSTRAINT provider_asset_mappings_source_symbol_format CHECK (source_symbol ~ '^[A-Za-z0-9._-]{1,16}$'),
    CONSTRAINT provider_asset_mappings_source_name_length CHECK (octet_length(source_name) BETWEEN 1 AND 128),
    CONSTRAINT provider_asset_mappings_source_name_trimmed CHECK (source_name = btrim(source_name)),
    CONSTRAINT provider_asset_mappings_seen_time_order CHECK (last_seen_at >= first_seen_at),
    CONSTRAINT provider_asset_mappings_review_state CHECK (
        (review_status = 'pending_review' AND canonical_asset_id IS NULL AND reviewed_at IS NULL)
        OR (review_status = 'approved' AND canonical_asset_id IS NOT NULL AND reviewed_at IS NOT NULL)
        OR (review_status = 'rejected' AND canonical_asset_id IS NULL AND reviewed_at IS NOT NULL)
    )
);

CREATE INDEX provider_asset_mappings_canonical_asset_idx
    ON provider_asset_mappings (canonical_asset_id)
    WHERE review_status = 'approved';

-- +goose Down
DROP TABLE provider_asset_mappings;
DROP TABLE assets;