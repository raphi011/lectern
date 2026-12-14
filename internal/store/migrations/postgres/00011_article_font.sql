-- +goose Up
ALTER TABLE users ADD COLUMN article_font TEXT NOT NULL DEFAULT 'literata'
    CHECK (article_font IN ('literata', 'newsreader', 'source-serif-4', 'source-sans-3'));

-- +goose Down
ALTER TABLE users DROP COLUMN article_font;
