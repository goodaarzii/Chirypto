-- +goose Up
CREATE TABLE user_preferences (
    user_id uuid PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    default_quote_currency text NOT NULL DEFAULT 'USD',
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT user_preferences_quote_currency_format CHECK (default_quote_currency ~ '^[A-Z]{3}$')
);

-- +goose Down
DROP TABLE user_preferences;