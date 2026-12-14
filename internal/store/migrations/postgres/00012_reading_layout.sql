-- +goose Up
ALTER TABLE users ADD COLUMN article_size TEXT NOT NULL DEFAULT 'standard'
    CHECK (article_size IN ('small', 'standard', 'large', 'largest'));
ALTER TABLE users ADD COLUMN article_width TEXT NOT NULL DEFAULT 'standard'
    CHECK (article_width IN ('narrow', 'standard', 'wide'));

-- +goose Down
ALTER TABLE users DROP COLUMN article_width;
ALTER TABLE users DROP COLUMN article_size;
