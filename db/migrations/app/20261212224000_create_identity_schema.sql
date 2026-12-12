-- +goose Up
CREATE TABLE users (
    id uuid PRIMARY KEY,
    email text NOT NULL,
    password_hash text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    disabled_at timestamptz,
    CONSTRAINT users_email_length CHECK (octet_length(email) BETWEEN 3 AND 254),
    CONSTRAINT users_email_trimmed CHECK (email = btrim(email)),
    CONSTRAINT users_password_hash_length CHECK (char_length(password_hash) BETWEEN 1 AND 1024),
    CONSTRAINT users_disabled_at_after_creation CHECK (disabled_at IS NULL OR disabled_at >= created_at)
);

CREATE UNIQUE INDEX users_email_lowercase_uq ON users (lower(email));

CREATE TABLE sessions (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users (id),
    created_at timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    CONSTRAINT sessions_expiry_after_creation CHECK (expires_at > created_at),
    CONSTRAINT sessions_revoked_at_after_creation CHECK (revoked_at IS NULL OR revoked_at >= created_at)
);

CREATE INDEX sessions_user_created_idx ON sessions (user_id, created_at DESC);

CREATE TABLE refresh_tokens (
    id uuid PRIMARY KEY,
    session_id uuid NOT NULL REFERENCES sessions (id),
    token_hash bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    consumed_at timestamptz,
    replaced_by_token_id uuid,
    CONSTRAINT refresh_tokens_token_hash_uq UNIQUE (token_hash),
    CONSTRAINT refresh_tokens_session_id_id_uq UNIQUE (session_id, id),
    CONSTRAINT refresh_tokens_hash_length CHECK (octet_length(token_hash) = 32),
    CONSTRAINT refresh_tokens_consumed_at_after_creation CHECK (consumed_at IS NULL OR consumed_at >= created_at),
    CONSTRAINT refresh_tokens_replacement_pair CHECK (
        (consumed_at IS NULL AND replaced_by_token_id IS NULL)
        OR (consumed_at IS NOT NULL AND replaced_by_token_id IS NOT NULL)
    ),
    CONSTRAINT refresh_tokens_replacement_same_session_fk
        FOREIGN KEY (session_id, replaced_by_token_id)
        REFERENCES refresh_tokens (session_id, id),
    CONSTRAINT refresh_tokens_replaced_by_not_self CHECK (replaced_by_token_id IS NULL OR replaced_by_token_id <> id)
);

CREATE UNIQUE INDEX refresh_tokens_one_unconsumed_per_session_uq
    ON refresh_tokens (session_id)
    WHERE consumed_at IS NULL;

CREATE UNIQUE INDEX refresh_tokens_single_predecessor_uq
    ON refresh_tokens (replaced_by_token_id)
    WHERE replaced_by_token_id IS NOT NULL;

-- +goose Down
DROP TABLE refresh_tokens;
DROP TABLE sessions;
DROP TABLE users;