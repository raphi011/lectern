-- Must stay structurally identical to migrations/sqlite/00008_reading_position.sql.

-- +goose Up
-- How far the user has read an article, in ten-thousandths of its length:
-- where the reader opens it again.
ALTER TABLE articles ADD COLUMN reading_position INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE articles DROP COLUMN reading_position;
