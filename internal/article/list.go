package article

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/raphi011/lectern/internal/store"
)

// PageSize is how many articles List returns at most.
const PageSize = 50

// View is a list of the library.
type View string

// Views.
const (
	Unread   View = "unread"
	Starred  View = "starred"
	Archived View = "archive"
)

// ParseView returns the view named s, Unread for anything else.
func ParseView(s string) View {
	switch v := View(s); v {
	case Starred, Archived:
		return v
	}
	return Unread
}

// view is the filter and sort column of a View. Sort columns are NOT NULL
// under their filter, so keyset paging on (column, id) is total.
func (v View) query() (filter, column string) {
	switch v {
	case Starred:
		return "saved_at IS NOT NULL AND starred_at IS NOT NULL", "starred_at"
	case Archived:
		return "saved_at IS NOT NULL AND archived_at IS NOT NULL", "archived_at"
	}
	return "saved_at IS NOT NULL AND archived_at IS NULL", "saved_at"
}

// listColumns are the columns a list shows: all but the article text.
const listColumns = `id, url, title, site, author, published_at, excerpt, '' AS markdown, word_count, fetch_status,
	fetch_error, saved_at, archived_at, starred_at, created_at, updated_at`

// List returns a page of the user's articles in v, newest first, only
// those tagged tag unless it is "". after is the cursor of the previous
// page, "" for the first. next is the cursor of the following page, "" on
// the last one.
func List(ctx context.Context, sc store.Scoped, v View, tag, after string) (articles []Article, next string, err error) {
	return ListN(ctx, sc, v, tag, after, PageSize)
}

// ListN is List with pages of limit articles.
func ListN(ctx context.Context, sc store.Scoped, v View, tag, after string, limit int) (articles []Article, next string, err error) {
	filter, column := v.query()
	q := `SELECT ` + listColumns + ` FROM articles WHERE user_id = ? AND ` + filter
	args := []any{sc.UserID()}
	if tag != "" {
		q += ` AND EXISTS (SELECT 1 FROM article_tags at JOIN tags t ON t.id = at.tag_id
			WHERE at.user_id = articles.user_id AND at.article_id = articles.id AND t.name_key = ?)`
		args = append(args, strings.ToLower(tag))
	}
	if at, id, ok := parseCursor(after); ok {
		q += ` AND (` + column + ` < ? OR (` + column + ` = ? AND id < ?))`
		args = append(args, at, at, id)
	}
	q += ` ORDER BY ` + column + ` DESC, id DESC LIMIT ?`
	args = append(args, limit+1)
	if err := sc.Read().Select(ctx, &articles, q, args...); err != nil {
		return nil, "", fmt.Errorf("article: list: %w", err)
	}
	if len(articles) > limit {
		articles = articles[:limit]
		last := articles[limit-1]
		next = cursor(v, last)
	}
	return articles, next, nil
}

// CountUnread counts the user's unread articles.
func CountUnread(ctx context.Context, sc store.Scoped) (int, error) {
	filter, _ := Unread.query()
	var n int
	if err := sc.Read().Get(ctx, &n, `SELECT COUNT(*) FROM articles WHERE user_id = ? AND `+filter, sc.UserID()); err != nil {
		return 0, fmt.Errorf("article: count unread: %w", err)
	}
	return n, nil
}

// cursor encodes the position after a, in v's sort order.
func cursor(v View, a Article) string {
	at := a.SavedAt
	switch v {
	case Starred:
		at = a.StarredAt
	case Archived:
		at = a.ArchivedAt
	}
	return cursorAt(*at, a.ID)
}

// cursorAt encodes the position after the row sorted at (at, id).
func cursorAt(at store.Time, id uuid.UUID) string {
	t, _ := at.Value()
	return fmt.Sprint(t) + "_" + id.String()
}

// Recent returns the limit saved articles the user opened last, latest
// first.
func Recent(ctx context.Context, sc store.Scoped, limit int) ([]Article, error) {
	var articles []Article
	err := sc.Read().Select(ctx, &articles, `SELECT `+listColumns+` FROM articles
		WHERE user_id = ? AND saved_at IS NOT NULL AND opened_at IS NOT NULL ORDER BY opened_at DESC, id DESC LIMIT ?`, sc.UserID(), limit)
	if err != nil {
		return nil, fmt.Errorf("article: recent: %w", err)
	}
	return articles, nil
}

// SetOpened records that the user opened an article in the reader.
func SetOpened(ctx context.Context, sc store.Scoped, id uuid.UUID, now time.Time) error {
	err := sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		_, err := q.Exec(ctx, `UPDATE articles SET opened_at = ? WHERE user_id = ? AND id = ?`, store.T(now), sc.UserID(), id)
		return err
	})
	if err != nil {
		return fmt.Errorf("article: set opened: %w", err)
	}
	return nil
}

func parseCursor(s string) (store.Time, uuid.UUID, bool) {
	ts, rawID, ok := strings.Cut(s, "_")
	if !ok {
		return store.Time{}, uuid.Nil, false
	}
	var t store.Time
	id, err := uuid.Parse(rawID)
	if err != nil || t.Scan(ts) != nil {
		return store.Time{}, uuid.Nil, false
	}
	return t, id, true
}
