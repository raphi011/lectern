-- Must stay structurally identical to migrations/sqlite/00006_search.sql.
-- The search index is the one part that differs: SQLite has an FTS5 table,
-- Postgres this expression index, which article.Search repeats verbatim.

-- +goose Up
-- markdown is cut to 100 000 characters because a tsvector holds at most 1 MB;
-- a longer article would otherwise fail to save.
CREATE INDEX articles_search ON articles USING gin ((
    setweight(to_tsvector('simple', title), 'A') ||
    setweight(to_tsvector('simple', site || ' ' || author), 'B') ||
    to_tsvector('simple', left(markdown, 100000))
));

-- +goose Down
DROP INDEX articles_search;
