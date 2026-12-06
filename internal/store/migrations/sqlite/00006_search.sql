-- +goose Up
-- Full-text search over articles (article.Search). The index keeps its own
-- copy of the text: an external-content table would be keyed by the
-- articles rowid, which VACUUM may renumber since articles has a TEXT key.
-- shortcut: deleting by the UNINDEXED article_id scans the index's rows; fine
-- for one household's libraries, key it by a stable integer if that grows.
CREATE VIRTUAL TABLE articles_fts USING fts5 (
    article_id UNINDEXED,
    title,
    site,
    author,
    markdown,
    tokenize = 'unicode61 remove_diacritics 2'
);

INSERT INTO articles_fts (article_id, title, site, author, markdown)
SELECT id, title, site, author, markdown FROM articles;

-- +goose StatementBegin
CREATE TRIGGER articles_fts_insert AFTER INSERT ON articles BEGIN
    INSERT INTO articles_fts (article_id, title, site, author, markdown)
    VALUES (new.id, new.title, new.site, new.author, new.markdown);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER articles_fts_update AFTER UPDATE OF title, site, author, markdown ON articles BEGIN
    DELETE FROM articles_fts WHERE article_id = old.id;
    INSERT INTO articles_fts (article_id, title, site, author, markdown)
    VALUES (new.id, new.title, new.site, new.author, new.markdown);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER articles_fts_delete AFTER DELETE ON articles BEGIN
    DELETE FROM articles_fts WHERE article_id = old.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER articles_fts_delete;
DROP TRIGGER articles_fts_update;
DROP TRIGGER articles_fts_insert;
DROP TABLE articles_fts;
