-- +goose Up
-- The repository enforces a 20-watchlist owner cap while holding the user row lock.
CREATE TABLE watchlists (
    id uuid PRIMARY KEY,
    owner_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name text NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT watchlists_name_length CHECK (char_length(btrim(name)) BETWEEN 1 AND 64)
);

CREATE INDEX watchlists_owner_created_idx ON watchlists (owner_id, created_at, id);

-- Unique positions constrained to 0..99 enforce the 100-item per-list ceiling.
CREATE TABLE watchlist_items (
    watchlist_id uuid NOT NULL REFERENCES watchlists (id) ON DELETE CASCADE,
    asset_id uuid NOT NULL,
    position integer NOT NULL,
    added_at timestamptz NOT NULL,
    CONSTRAINT watchlist_items_position_uq UNIQUE (watchlist_id, position) DEFERRABLE INITIALLY DEFERRED,
    CONSTRAINT watchlist_items_position_range CHECK (position BETWEEN 0 AND 99),
    PRIMARY KEY (watchlist_id, asset_id)
);

-- +goose Down
DROP TABLE watchlist_items;
DROP TABLE watchlists;