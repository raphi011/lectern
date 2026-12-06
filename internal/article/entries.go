package article

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/raphi011/lectern/internal/fetch"
	"github.com/raphi011/lectern/internal/store"
)

// Entry is an item of a feed, before it becomes an article row.
type Entry struct {
	URL     string
	Title   string
	Excerpt string
	// Published is nil when the feed does not say.
	Published *time.Time
}

// AddEntries adds a feed's entries the user has no article for yet, as
// unsaved articles, and returns the ids and links of the new ones. An
// article the user has already gets the entry's date if it had none, as
// when a site's rule gains a date selector. Entries without a valid link
// are skipped.
func AddEntries(ctx context.Context, q store.Querier, user, feed uuid.UUID, entries []Entry, now time.Time) (added map[uuid.UUID]string, err error) {
	added = map[uuid.UUID]string{}
	// Sources list newest first; adding the last first gives the first the
	// newest id, so undated entries keep their order (FeedEntries).
	for _, e := range slices.Backward(entries) {
		u, err := fetch.ParseURL(e.URL)
		if err != nil || len(u.String()) > maxURLLen {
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
		// RETURNING gives the new id, the existing one when only the date
		// was filled in, or no row when nothing changed.
		var got uuid.UUID
		err = q.Get(ctx, &got, `INSERT INTO articles (id, user_id, url, url_key, title, site, author, published_at, excerpt,
				markdown, word_count, fetch_status, fetch_error, feed_id, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, '', ?, ?, '', 0, 'pending', '', ?, ?, ?)
			ON CONFLICT (user_id, url_key) DO UPDATE SET published_at = excluded.published_at
				WHERE articles.published_at IS NULL AND excluded.published_at IS NOT NULL
			RETURNING id`,
			id, user, u.String(), Key(u), title, strings.TrimPrefix(u.Hostname(), "www."), published, e.Excerpt,
			feed, store.T(now), store.T(now))
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return nil, fmt.Errorf("article: add entry: %w", err)
		case got == id:
			added[id] = u.String()
		}
	}
	return added, nil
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

// FeedEntry is an article that came from a feed, with the feed's title.
type FeedEntry struct {
	Article
	FeedID    uuid.UUID `db:"feed_id"`
	FeedTitle string    `db:"feed_title"`
}

// Open reports whether the entry still waits for the user: neither saved
// nor archived.
func (e FeedEntry) Open() bool { return e.SavedAt == nil && e.ArchivedAt == nil }

// FeedEntries returns the entries of feed, or of every feed for uuid.Nil,
// newest first: only open ones (FeedEntry.Open) unless all is set.
// shortcut: no paging, the newest EntryLimit entries only; page once feeds outgrow it.
func FeedEntries(ctx context.Context, sc store.Scoped, feed uuid.UUID, all bool) ([]FeedEntry, error) {
	q := `SELECT ` + listColumns + `, feed_id,
			(SELECT f.title FROM feeds f WHERE f.user_id = articles.user_id AND f.id = articles.feed_id) AS feed_title
		FROM articles WHERE user_id = ? AND feed_id IS NOT NULL`
	args := []any{sc.UserID()}
	if feed != uuid.Nil {
		q += ` AND feed_id = ?`
		args = append(args, feed)
	}
	if !all {
		q += ` AND saved_at IS NULL AND archived_at IS NULL`
	}
	q += ` ORDER BY COALESCE(published_at, created_at) DESC, id DESC LIMIT ?`
	args = append(args, EntryLimit)
	var out []FeedEntry
	if err := sc.Read().Select(ctx, &out, q, args...); err != nil {
		return nil, fmt.Errorf("article: feed entries: %w", err)
	}
	return out, nil
}

// ArchiveEntries archives the open entries of feed, or of every feed for
// uuid.Nil, that were found up to before, so entries that arrived after
// the user looked stay open. It returns how many it archived.
func ArchiveEntries(ctx context.Context, sc store.Scoped, feed uuid.UUID, before, now time.Time) (int, error) {
	q := `UPDATE articles SET archived_at = ?, updated_at = ?
		WHERE user_id = ? AND feed_id IS NOT NULL AND saved_at IS NULL AND archived_at IS NULL AND created_at <= ?`
	args := []any{store.T(now), store.T(now), sc.UserID(), store.T(before)}
	if feed != uuid.Nil {
		q += ` AND feed_id = ?`
		args = append(args, feed)
	}
	var n int64
	err := sc.Tx(ctx, func(ctx context.Context, tx store.Querier) error {
		res, err := tx.Exec(ctx, q, args...)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("article: archive entries: %w", err)
	}
	return int(n), nil
}
