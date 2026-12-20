-- +goose Up
ALTER TABLE user_preferences
    ADD COLUMN theme text NOT NULL DEFAULT 'system',
    ADD COLUMN compact_mode boolean NOT NULL DEFAULT false,
    ADD COLUMN notifications_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN notification_frequency text NOT NULL DEFAULT 'immediate',
    ADD CONSTRAINT user_preferences_theme_check CHECK (theme IN ('system', 'light', 'dark')),
    ADD CONSTRAINT user_preferences_notification_frequency_check CHECK (
        notification_frequency IN ('immediate', 'daily', 'never')
    );

CREATE TABLE user_preference_audit_events (
    id uuid PRIMARY KEY,
    owner_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    event_type text NOT NULL,
    occurred_at timestamptz NOT NULL,
    CONSTRAINT user_preference_audit_events_type_check CHECK (event_type = 'preferences_updated')
);

-- +goose Down
DROP TABLE user_preference_audit_events;

ALTER TABLE user_preferences
    DROP CONSTRAINT user_preferences_notification_frequency_check,
    DROP CONSTRAINT user_preferences_theme_check,
    DROP COLUMN notification_frequency,
    DROP COLUMN notifications_enabled,
    DROP COLUMN compact_mode,
    DROP COLUMN theme;