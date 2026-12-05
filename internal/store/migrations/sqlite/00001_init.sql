-- Conventions:
-- * IDs are UUIDv7 as TEXT; timestamps are fixed-width UTC TEXT bound from Go.
-- * Tables holding a user's data carry user_id and filter every query on it.

-- +goose Up
CREATE TABLE users (
    id            TEXT PRIMARY KEY,
    username      TEXT NOT NULL,
    username_key  TEXT NOT NULL UNIQUE,
    name          TEXT NOT NULL,
    email         TEXT,
    password_hash TEXT NOT NULL, -- empty: signs in with single sign-on only
    role          TEXT NOT NULL CHECK (role IN ('admin', 'member')),
    theme         TEXT NOT NULL CHECK (theme IN ('system', 'light', 'dark')),
    language      TEXT,
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL
) STRICT;

CREATE TABLE sessions (
    id           TEXT PRIMARY KEY, -- SHA-256 of the session token, hex
    user_id      TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    user_agent   TEXT NOT NULL,
    expires_at   TEXT NOT NULL,
    last_seen_at TEXT NOT NULL,
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL
) STRICT;

CREATE INDEX sessions_user ON sessions (user_id);
CREATE INDEX sessions_expires ON sessions (expires_at);

-- An OpenID Connect identity (issuer, subject) signs in as one account.
CREATE TABLE user_identities (
    issuer     TEXT NOT NULL,
    subject    TEXT NOT NULL,
    user_id    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    PRIMARY KEY (issuer, subject),
    UNIQUE (user_id, issuer)
) STRICT;

-- Server-wide settings that belong to no user, e.g. base_url when
-- LECTERN_BASE_URL is unset. One row per key.
CREATE TABLE server_settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;

-- +goose Down
DROP TABLE server_settings;
DROP TABLE user_identities;
DROP TABLE sessions;
DROP TABLE users;
