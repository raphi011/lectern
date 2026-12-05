-- +goose Up
-- A token a user made to reach their library from another app, such as an
-- e-reader's OPDS client. The database only sees its hash.
CREATE TABLE api_tokens (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    token_hash   TEXT NOT NULL UNIQUE, -- SHA-256 of the token, hex
    last_used_at TEXT,
    created_at   TEXT NOT NULL
) STRICT;

CREATE INDEX api_tokens_user ON api_tokens (user_id);

-- When the user last signed in. Tokens work until MaxSessionAge after it,
-- so an account removed at the single sign-on provider loses them too.
ALTER TABLE users ADD COLUMN signed_in_at TEXT;
UPDATE users SET signed_in_at = (SELECT MAX(created_at) FROM sessions WHERE sessions.user_id = users.id);

-- +goose Down
ALTER TABLE users DROP COLUMN signed_in_at;
DROP TABLE api_tokens;
