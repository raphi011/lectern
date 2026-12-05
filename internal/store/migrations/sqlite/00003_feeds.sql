-- +goose Up
-- A feed one user follows. Two users following the same feed have two rows.
CREATE TABLE feeds (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    url             TEXT NOT NULL,
    url_key         TEXT NOT NULL, -- normalised url, for spotting duplicates
    title           TEXT NOT NULL,
    site_url        TEXT NOT NULL,
    save_all        INTEGER NOT NULL CHECK (save_all IN (0, 1)),
    default_tags    TEXT NOT NULL, -- comma-separated tag names for saved entries
    etag            TEXT NOT NULL,
    last_modified   TEXT NOT NULL,
    fetch_error     TEXT NOT NULL, -- why the last check failed, '' if it worked
    error_count     INTEGER NOT NULL, -- failed checks in a row, for backoff
    last_fetched_at TEXT,
    next_fetch_at   TEXT NOT NULL,
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL,
    UNIQUE (user_id, url_key)
) STRICT;

CREATE INDEX feeds_next_fetch ON feeds (next_fetch_at);

-- A feed entry is an article row with feed_id set and saved_at NULL.
ALTER TABLE articles ADD COLUMN feed_id TEXT REFERENCES feeds (id) ON DELETE SET NULL;
CREATE INDEX articles_user_feed ON articles (user_id, feed_id);
-- Saved articles still waiting for their first fetch, as after an import.
CREATE INDEX articles_pending ON articles (fetch_status, updated_at);

-- Tags are flat names per user.
CREATE TABLE tags (
    id         TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    name_key   TEXT NOT NULL, -- lower case, for matching
    created_at TEXT NOT NULL,
    UNIQUE (user_id, name_key)
) STRICT;

CREATE TABLE article_tags (
    user_id    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    article_id TEXT NOT NULL REFERENCES articles (id) ON DELETE CASCADE,
    tag_id     TEXT NOT NULL REFERENCES tags (id) ON DELETE CASCADE,
    PRIMARY KEY (article_id, tag_id)
) STRICT;

CREATE INDEX article_tags_tag ON article_tags (tag_id);

-- +goose Down
DROP TABLE article_tags;
DROP TABLE tags;
DROP INDEX articles_pending;
DROP INDEX articles_user_feed;
ALTER TABLE articles DROP COLUMN feed_id;
DROP TABLE feeds;
