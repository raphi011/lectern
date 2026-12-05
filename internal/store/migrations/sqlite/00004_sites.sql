-- +goose Up
-- A site without a feed is a feeds row of kind 'site': url is the list
-- page, and the selectors say where its posts are (see package feed).
ALTER TABLE feeds ADD COLUMN kind TEXT NOT NULL DEFAULT 'feed' CHECK (kind IN ('feed', 'site'));
ALTER TABLE feeds ADD COLUMN link_selector TEXT NOT NULL DEFAULT ''; -- CSS selector of post links
ALTER TABLE feeds ADD COLUMN title_selector TEXT NOT NULL DEFAULT ''; -- '' means the link text
ALTER TABLE feeds ADD COLUMN date_selector TEXT NOT NULL DEFAULT ''; -- '' means no dates

-- +goose Down
ALTER TABLE feeds DROP COLUMN date_selector;
ALTER TABLE feeds DROP COLUMN title_selector;
ALTER TABLE feeds DROP COLUMN link_selector;
ALTER TABLE feeds DROP COLUMN kind;
