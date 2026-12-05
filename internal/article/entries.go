package article

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/raphi011/lectern/internal/fetch"
	"github.com/raphi011/lectern/internal/store"
)

// EntryRetention is how long an unsaved feed entry is kept.
const EntryRetention = 30 * 24 * time.Hour

// Entry is an item of a feed, before it becomes an article row.
type Entry struct {
	URL     string
	Title   string
	Excerpt string
	// Published is nil when the feed does not say.
	Published *time.Time
}

// AddEntries adds a feed's entries the user has no article for yet, as
// unsaved articles, and returns the ids and links of the new ones. Entries
// published before the retention window are left out, so ones the feed
// still lists are not added again after they were pruned. Entries without
// a valid link are skipped.
func AddEntries(ctx context.Context, q store.Querier, user, feed uuid.UUID, entries []Entry, now time.Time) (added map[uuid.UUID]string, err error) {
	cutoff := now.Add(-EntryRetention)
	added = map[uuid.UUID]string{}
	// Sources list newest first; adding the last first gives the first the
	// newest id, so undated entries keep their order (FeedEntries).
	for _, e := range slices.Backward(entries) {
		u, err := fetch.ParseURL(e.URL)
		if err != nil || len(u.String()) > maxURLLen || (e.Published != nil && e.Published.Before(cutoff)) {
			continue
		}
		var published *store.Time
		if e.Published != nil {
			t := store.T(*e.Published)
			published = &t
		}
		title := e.Title
		if title == "" {
			title = u.String()
		}
		id := store.NewID()
		res, err := q.Exec(ctx, `INSERT INTO articles (id, user_id, url, url_key, title, site, author, published_at, excerpt,
				markdown, word_count, fetch_status, fetch_error, feed_id, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, '', ?, ?, '', 0, 'pending', '', ?, ?, ?)
			ON CONFLICT (user_id, url_key) DO NOTHING`,
			id, user, u.String(), Key(u), title, strings.TrimPrefix(u.Hostname(), "www."), published, e.Excerpt,
			feed, store.T(now), store.T(now))
		if err != nil {
			return nil, fmt.Errorf("article: add entry: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return nil, err
		} else if n == 1 {
			added[id] = u.String()
		}
	}
	return added, nil
}

// PruneEntries deletes a feed's unsaved entries created before the
// retention window that the feed no longer lists (current holds the links
// it lists now). Ones it still lists stay, so they are not added again.
func PruneEntries(ctx context.Context, q store.Querier, user, feed uuid.UUID, current []string, now time.Time) error {
	query := `DELETE FROM articles WHERE user_id = ? AND feed_id = ? AND saved_at IS NULL AND created_at < ?`
	args := []any{user, feed, store.T(now.Add(-EntryRetention))}
	var keys []string
	for _, raw := range current {
		if u, err := fetch.ParseURL(raw); err == nil {
			keys = append(keys, Key(u))
		}
	}
	if len(keys) > 0 {
		query += ` AND url_key NOT IN (?` + strings.Repeat(", ?", len(keys)-1) + `)`
		for _, k := range keys {
			args = append(args, k)
		}
	}
	if _, err := q.Exec(ctx, query, args...); err != nil {
		return fmt.Errorf("article: prune entries: %w", err)
	}
	return nil
}

// DeleteEntries deletes a feed's unsaved entries, before the feed goes.
func DeleteEntries(ctx context.Context, q store.Querier, user, feed uuid.UUID) error {
	if _, err := q.Exec(ctx, `DELETE FROM articles WHERE user_id = ? AND feed_id = ? AND saved_at IS NULL`, user, feed); err != nil {
		return fmt.Errorf("article: delete entries: %w", err)
	}
	return nil
}

// EntryLimit is how many entries FeedEntries returns at most.
const EntryLimit = 200

// FeedEntries returns a feed's entries, saved or not, newest first.
// shortcut: no paging, the retention window keeps a feed's entries few; page if feeds that save everything grow long.
func FeedEntries(ctx context.Context, sc store.Scoped, feed uuid.UUID) ([]Article, error) {
	var out []Article
	if err := sc.Read().Select(ctx, &out, `SELECT `+listColumns+` FROM articles WHERE user_id = ? AND feed_id = ?
		ORDER BY COALESCE(published_at, created_at) DESC, id DESC LIMIT ?`, sc.UserID(), feed, EntryLimit); err != nil {
		return nil, fmt.Errorf("article: feed entries: %w", err)
	}
	return out, nil
}
