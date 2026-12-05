-- Must stay structurally identical to migrations/sqlite/00002_articles.sql.

-- +goose Up
CREATE TABLE articles (
    id           uuid PRIMARY KEY,
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    url          text NOT NULL,
    url_key      text NOT NULL, -- normalised url, for spotting duplicates
    title        text NOT NULL,
    site         text NOT NULL,
    author       text NOT NULL,
    published_at timestamptz,
    excerpt      text NOT NULL,
    markdown     text NOT NULL,
    word_count   integer NOT NULL,
    fetch_status text NOT NULL CHECK (fetch_status IN ('pending', 'done', 'failed')),
    fetch_error  text NOT NULL,
    saved_at     timestamptz,
    archived_at  timestamptz,
    starred_at   timestamptz,
    created_at   timestamptz NOT NULL,
    updated_at   timestamptz NOT NULL,
    UNIQUE (user_id, url_key)
);

CREATE INDEX articles_user_saved ON articles (user_id, saved_at);

-- +goose Down
DROP TABLE articles;
