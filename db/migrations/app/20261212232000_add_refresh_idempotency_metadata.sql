-- +goose Up
ALTER TABLE refresh_tokens
    ADD COLUMN idempotency_key_hash bytea,
    ADD COLUMN derivation_key_id text;

ALTER TABLE refresh_tokens
    ADD CONSTRAINT refresh_tokens_rotation_metadata_pair CHECK (
        (idempotency_key_hash IS NULL AND derivation_key_id IS NULL)
        OR (
            consumed_at IS NOT NULL
            AND replaced_by_token_id IS NOT NULL
            AND idempotency_key_hash IS NOT NULL
            AND octet_length(idempotency_key_hash) = 32
            AND derivation_key_id IS NOT NULL
            AND char_length(derivation_key_id) BETWEEN 1 AND 64
        )
    );

-- +goose Down
ALTER TABLE refresh_tokens
    DROP CONSTRAINT refresh_tokens_rotation_metadata_pair;

ALTER TABLE refresh_tokens
    DROP COLUMN idempotency_key_hash,
    DROP COLUMN derivation_key_id;