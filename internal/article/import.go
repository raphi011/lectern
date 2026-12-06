package article

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/raphi011/lectern/internal/fetch"
	"github.com/raphi011/lectern/internal/form"
	"github.com/raphi011/lectern/internal/store"
)

// Imported is a link from another read-later service.
type Imported struct {
	URL      string
	Title    string
	SavedAt  time.Time
	Archived bool
	Tags     []string
}

// ParseInstapaper reads an Instapaper CSV export: URL, Title, Selection,
// Folder, Timestamp and, in newer exports, Tags. The Archive folder marks
// a link archived, Unread is the default, and every other folder becomes a
// tag. Rows without a usable link are skipped. An unreadable file is a
// form.FieldErrors for field "file".
func ParseInstapaper(r io.Reader) ([]Imported, error) {
	bad := form.FieldErrors{"file": "import.error.instapaper"}
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	head, err := cr.Read()
	if err != nil {
		return nil, bad
	}
	col := map[string]int{}
	for i, h := range head {
		col[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))] = i
	}
	if _, ok := col["url"]; !ok {
		return nil, bad
	}
	field := func(rec []string, name string) string {
		if i, ok := col[name]; ok && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	var out []Imported
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, bad
		}
		u, err := fetch.ParseURL(field(rec, "url"))
		if err != nil || len(u.String()) > maxURLLen {
			continue
		}
		im := Imported{URL: u.String(), Title: field(rec, "title")}
		if sec, err := strconv.ParseInt(field(rec, "timestamp"), 10, 64); err == nil && sec > 0 {
			im.SavedAt = time.Unix(sec, 0)
		}
		switch folder := field(rec, "folder"); strings.ToLower(folder) {
		case "", "unread":
		case "archive":
			im.Archived = true
		default:
			im.Tags = append(im.Tags, folder)
		}
		im.Tags = append(im.Tags, instapaperTags(field(rec, "tags"))...)
		im.Tags, _ = ParseTags(strings.Join(im.Tags, ","))
		out = append(out, im)
	}
	return out, nil
}

// instapaperTags reads the Tags column: a JSON array of names, or names
// separated by commas.
func instapaperTags(s string) []string {
	var names []string
	if json.Unmarshal([]byte(s), &names) == nil {
		return names
	}
	var objs []struct{ Name string }
	if json.Unmarshal([]byte(s), &objs) == nil {
		for _, o := range objs {
			names = append(names, o.Name)
		}
		return names
	}
	return strings.Split(s, ",")
}

// importBatch is how many links one import transaction writes.
const importBatch = 100

// Import adds links to the user's library with their saved date, archive
// state and tags, waiting to be fetched (AwaitingFetch, Refetch), and returns how
// many were new. A link already saved keeps its state and gains the tags;
// an unsaved feed entry becomes saved.
func Import(ctx context.Context, sc store.Scoped, links []Imported, now time.Time) (added int, err error) {
	for start := 0; start < len(links); start += importBatch {
		batch := links[start:min(start+importBatch, len(links))]
		err := sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
			for _, l := range batch {
				n, err := importOne(ctx, q, sc.UserID(), l, now)
				if err != nil {
					return err
				}
				added += n
			}
			return nil
		})
		if err != nil {
			return added, fmt.Errorf("article: import: %w", err)
		}
	}
	return added, nil
}

func importOne(ctx context.Context, q store.Querier, user uuid.UUID, l Imported, now time.Time) (int, error) {
	u, err := fetch.ParseURL(l.URL)
	if err != nil {
		return 0, nil
	}
	saved := store.T(now)
	if !l.SavedAt.IsZero() && l.SavedAt.Before(now) {
		saved = store.T(l.SavedAt)
	}
	var archived *store.Time
	if l.Archived {
		archived = &saved
	}
	title := l.Title
	if title == "" {
		title = u.String()
	}
	newID := store.NewID()
	res, err := q.Exec(ctx, `INSERT INTO articles (id, short_id, user_id, url, url_key, title, site, author, excerpt, markdown,
			word_count, fetch_status, fetch_error, saved_at, archived_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, '', '', '', 0, 'pending', '', ?, ?, ?, ?)
		ON CONFLICT (user_id, url_key) DO NOTHING`,
		newID, ShortID(newID), user, u.String(), Key(u), title, strings.TrimPrefix(u.Hostname(), "www."),
		saved, archived, store.T(now), store.T(now))
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if n == 0 {
		if _, err := q.Exec(ctx, `UPDATE articles SET saved_at = ?, archived_at = ?, updated_at = ?
			WHERE user_id = ? AND url_key = ? AND saved_at IS NULL`, saved, archived, store.T(now), user, Key(u)); err != nil {
			return 0, err
		}
	}
	var id uuid.UUID
	if err := q.QueryRow(ctx, `SELECT id FROM articles WHERE user_id = ? AND url_key = ?`, user, Key(u)).Scan(&id); err != nil {
		return 0, err
	}
	return int(n), addTags(ctx, q, user, id, l.Tags, now)
}

// Due is an article or feed of some user that background work is due for.
type Due struct {
	ID     uuid.UUID `db:"id"`
	UserID uuid.UUID `db:"user_id"`
}

// AwaitingFetch returns saved articles of any user still waiting for their
// first fetch, oldest first. Only rows untouched since before are
// returned, so a save fetching in a request right now is left alone.
func AwaitingFetch(ctx context.Context, sys store.System, before time.Time, limit int) ([]Due, error) {
	var out []Due
	if err := sys.Read().Select(ctx, &out, `SELECT id, user_id FROM articles
		WHERE fetch_status = 'pending' AND saved_at IS NOT NULL AND updated_at < ?
		ORDER BY updated_at, id LIMIT ?`, store.T(before), limit); err != nil {
		return nil, fmt.Errorf("article: pending: %w", err)
	}
	return out, nil
}
