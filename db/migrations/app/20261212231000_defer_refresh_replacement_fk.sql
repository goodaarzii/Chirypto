-- +goose Up
ALTER TABLE refresh_tokens
    DROP CONSTRAINT refresh_tokens_replacement_same_session_fk;

ALTER TABLE refresh_tokens
    ADD CONSTRAINT refresh_tokens_replacement_same_session_fk
    FOREIGN KEY (session_id, replaced_by_token_id)
    REFERENCES refresh_tokens (session_id, id)
    DEFERRABLE INITIALLY DEFERRED;

-- +goose Down
ALTER TABLE refresh_tokens
    DROP CONSTRAINT refresh_tokens_replacement_same_session_fk;

ALTER TABLE refresh_tokens
    ADD CONSTRAINT refresh_tokens_replacement_same_session_fk
    FOREIGN KEY (session_id, replaced_by_token_id)
    REFERENCES refresh_tokens (session_id, id);