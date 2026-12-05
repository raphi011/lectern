-- +goose Up
-- One row per link a user has: a saved article now, an unsaved feed entry
-- later (saved_at IS NULL). The article text is markdown; the fetched page
-- and its images live under the data directory.
CREATE TABLE articles (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    url          TEXT NOT NULL,
    url_key      TEXT NOT NULL, -- normalised url, for spotting duplicates
    title        TEXT NOT NULL,
    site         TEXT NOT NULL,
    author       TEXT NOT NULL,
    published_at TEXT,
    excerpt      TEXT NOT NULL,
    markdown     TEXT NOT NULL,
    word_count   INTEGER NOT NULL,
    fetch_status TEXT NOT NULL CHECK (fetch_status IN ('pending', 'done', 'failed')),
    fetch_error  TEXT NOT NULL,
    saved_at     TEXT,
    archived_at  TEXT,
    starred_at   TEXT,
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL,
    UNIQUE (user_id, url_key)
) STRICT;

CREATE INDEX articles_user_saved ON articles (user_id, saved_at);

-- +goose Down
DROP TABLE articles;
