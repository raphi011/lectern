-- +goose Up
-- The id an article's address shows: the last group of its id, 12 hex
-- digits, unique per user (article.ShortID).
ALTER TABLE articles ADD COLUMN short_id TEXT NOT NULL DEFAULT '';
UPDATE articles SET short_id = substr(CAST(id AS TEXT), 25);
CREATE UNIQUE INDEX articles_short ON articles (user_id, short_id);

-- +goose Down
DROP INDEX articles_short;
ALTER TABLE articles DROP COLUMN short_id;
