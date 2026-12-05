-- Must stay structurally identical to migrations/sqlite/00004_sites.sql.

-- +goose Up
ALTER TABLE feeds ADD COLUMN kind text NOT NULL DEFAULT 'feed' CHECK (kind IN ('feed', 'site'));
ALTER TABLE feeds ADD COLUMN link_selector text NOT NULL DEFAULT '';
ALTER TABLE feeds ADD COLUMN title_selector text NOT NULL DEFAULT '';
ALTER TABLE feeds ADD COLUMN date_selector text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE feeds DROP COLUMN date_selector;
ALTER TABLE feeds DROP COLUMN title_selector;
ALTER TABLE feeds DROP COLUMN link_selector;
ALTER TABLE feeds DROP COLUMN kind;
