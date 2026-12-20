-- +goose Up
CREATE TABLE watchlist_audit_events (
    id uuid PRIMARY KEY,
    owner_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    watchlist_id uuid NOT NULL,
    event_type text NOT NULL,
    occurred_at timestamptz NOT NULL,
    CONSTRAINT watchlist_audit_events_type_check CHECK (event_type IN (
        'watchlist_created',
        'watchlist_renamed',
        'watchlist_deleted',
        'watchlist_asset_added',
        'watchlist_asset_removed',
        'watchlist_items_reordered'
    ))
);

-- +goose Down
DROP TABLE watchlist_audit_events;