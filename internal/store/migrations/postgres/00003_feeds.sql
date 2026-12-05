-- Must stay structurally identical to migrations/sqlite/00003_feeds.sql.

-- +goose Up
CREATE TABLE feeds (
    id              uuid PRIMARY KEY,
    user_id         uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    url             text NOT NULL,
    url_key         text NOT NULL, -- normalised url, for spotting duplicates
    title           text NOT NULL,
    site_url        text NOT NULL,
    save_all        boolean NOT NULL,
    default_tags    text NOT NULL, -- comma-separated tag names for saved entries
    etag            text NOT NULL,
    last_modified   text NOT NULL,
    fetch_error     text NOT NULL, -- why the last check failed, '' if it worked
    error_count     integer NOT NULL, -- failed checks in a row, for backoff
    last_fetched_at timestamptz,
    next_fetch_at   timestamptz NOT NULL,
    created_at      timestamptz NOT NULL,
    updated_at      timestamptz NOT NULL,
    UNIQUE (user_id, url_key)
);

CREATE INDEX feeds_next_fetch ON feeds (next_fetch_at);

ALTER TABLE articles ADD COLUMN feed_id uuid REFERENCES feeds (id) ON DELETE SET NULL;
CREATE INDEX articles_user_feed ON articles (user_id, feed_id);
CREATE INDEX articles_pending ON articles (fetch_status, updated_at);

CREATE TABLE tags (
    id         uuid PRIMARY KEY,
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name       text NOT NULL,
    name_key   text NOT NULL, -- lower case, for matching
    created_at timestamptz NOT NULL,
    UNIQUE (user_id, name_key)
);

CREATE TABLE article_tags (
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    article_id uuid NOT NULL REFERENCES articles (id) ON DELETE CASCADE,
    tag_id     uuid NOT NULL REFERENCES tags (id) ON DELETE CASCADE,
    PRIMARY KEY (article_id, tag_id)
);

CREATE INDEX article_tags_tag ON article_tags (tag_id);

-- +goose Down
DROP TABLE article_tags;
DROP TABLE tags;
DROP INDEX articles_pending;
DROP INDEX articles_user_feed;
ALTER TABLE articles DROP COLUMN feed_id;
DROP TABLE feeds;
