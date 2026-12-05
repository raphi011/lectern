-- Must stay structurally identical to migrations/sqlite/00001_init.sql;
-- TestSchemaParity compares the two.

-- +goose Up
CREATE TABLE users (
    id            uuid PRIMARY KEY,
    username      text NOT NULL,
    username_key  text NOT NULL UNIQUE,
    name          text NOT NULL,
    email         text,
    password_hash text NOT NULL, -- empty: signs in with single sign-on only
    role          text NOT NULL CHECK (role IN ('admin', 'member')),
    theme         text NOT NULL CHECK (theme IN ('system', 'light', 'dark')),
    language      text,
    created_at    timestamptz NOT NULL,
    updated_at    timestamptz NOT NULL
);

CREATE TABLE sessions (
    id           text PRIMARY KEY, -- SHA-256 of the session token, hex
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    user_agent   text NOT NULL,
    expires_at   timestamptz NOT NULL,
    last_seen_at timestamptz NOT NULL,
    created_at   timestamptz NOT NULL,
    updated_at   timestamptz NOT NULL
);

CREATE INDEX sessions_user ON sessions (user_id);
CREATE INDEX sessions_expires ON sessions (expires_at);

-- An OpenID Connect identity (issuer, subject) signs in as one account.
CREATE TABLE user_identities (
    issuer     text NOT NULL,
    subject    text NOT NULL,
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (issuer, subject),
    UNIQUE (user_id, issuer)
);

-- Server-wide settings that belong to no user, e.g. base_url when
-- LECTERN_BASE_URL is unset. One row per key.
CREATE TABLE server_settings (
    key        text PRIMARY KEY,
    value      text NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL
);

-- +goose Down
DROP TABLE server_settings;
DROP TABLE user_identities;
DROP TABLE sessions;
DROP TABLE users;
