-- Must stay structurally identical to migrations/sqlite/00009_opened_at.sql.

-- +goose Up
-- When the user last opened an article in the reader: the search page lists
-- the latest ones before a search.
ALTER TABLE articles ADD COLUMN opened_at timestamptz;
CREATE INDEX articles_opened ON articles (user_id, opened_at);

-- +goose Down
DROP INDEX articles_opened;
ALTER TABLE articles DROP COLUMN opened_at;
