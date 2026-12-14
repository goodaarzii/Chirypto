-- +goose Up
ALTER TABLE sessions
    ADD CONSTRAINT sessions_user_id_id_uq UNIQUE (user_id, id);

CREATE TABLE auth_audit_events (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    event_type text NOT NULL,
    user_id uuid,
    session_id uuid,
    occurred_at timestamptz NOT NULL,
    CONSTRAINT auth_audit_events_event_type CHECK (
        event_type IN (
            'registration_succeeded',
            'login_succeeded',
            'login_failed',
            'refresh_rotated',
            'refresh_reuse_detected',
            'session_revoked'
        )
    ),
    CONSTRAINT auth_audit_events_identity_fields CHECK (
        (event_type = 'login_failed' AND user_id IS NULL AND session_id IS NULL)
        OR
        (event_type <> 'login_failed' AND user_id IS NOT NULL AND session_id IS NOT NULL)
    ),
    CONSTRAINT auth_audit_events_user_session_fk
        FOREIGN KEY (user_id, session_id) REFERENCES sessions (user_id, id)
);

-- +goose Down
DROP TABLE auth_audit_events;
ALTER TABLE sessions DROP CONSTRAINT sessions_user_id_id_uq;