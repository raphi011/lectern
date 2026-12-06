-- Must stay structurally identical to migrations/sqlite/00007_fetched_url.sql.

-- +goose Up
-- Where an article's stored page came from, after redirects: what its
-- relative links are resolved against when it is extracted again. Empty
-- for articles fetched before this column and for pages from the user's
-- browser.
ALTER TABLE articles ADD COLUMN fetched_url TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE articles DROP COLUMN fetched_url;
