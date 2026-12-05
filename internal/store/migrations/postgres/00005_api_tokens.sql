-- Must stay structurally identical to migrations/sqlite/00005_api_tokens.sql.

-- +goose Up
CREATE TABLE api_tokens (
    id           uuid PRIMARY KEY,
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         text NOT NULL,
    token_hash   text NOT NULL UNIQUE, -- SHA-256 of the token, hex
    last_used_at timestamptz,
    created_at   timestamptz NOT NULL
);

CREATE INDEX api_tokens_user ON api_tokens (user_id);

ALTER TABLE users ADD COLUMN signed_in_at timestamptz;
UPDATE users SET signed_in_at = (SELECT MAX(created_at) FROM sessions WHERE sessions.user_id = users.id);

-- +goose Down
ALTER TABLE users DROP COLUMN signed_in_at;
DROP TABLE api_tokens;
