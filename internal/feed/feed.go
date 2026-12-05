// Package feed follows RSS and Atom feeds: SQL, validation, fetching and
// parsing feeds, polling them and OPML. Entries become unsaved articles
// (package article).
package feed

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/fetch"
	"github.com/raphi011/lectern/internal/form"
	"github.com/raphi011/lectern/internal/store"
)

// Polling. A feed is checked every Interval; after failed checks the wait
// doubles per failure, up to MaxBackoff.
const (
	Interval   = time.Hour
	MaxBackoff = 24 * time.Hour
	// fetchBudget bounds one check, discovery included.
	fetchBudget = 30 * time.Second
	maxURLLen   = 2048
)

// ErrNotFound means the user has no feed with that id.
var ErrNotFound = errors.New("feed: not found")

// ErrNoFeed means a page advertises no feed; it may be followed as a site
// (Preview, AddSite).
var ErrNoFeed = errors.New("feed: page advertises no feed")

// Feed is a feed the user follows, or a site without one (Kind).
type Feed struct {
	ID          uuid.UUID          `db:"id"`
	Kind        string             `db:"kind"`
	URL         string             `db:"url"`
	Title       string             `db:"title"`
	SiteURL     string             `db:"site_url"`
	SaveAll     bool               `db:"save_all"`
	DefaultTags string             `db:"default_tags"`
	ETag        string             `db:"etag"`
	LastMod     string             `db:"last_modified"`
	FetchError  article.FetchError `db:"fetch_error"`
	ErrorCount  int                `db:"error_count"`
	LastFetched *store.Time        `db:"last_fetched_at"`
	LinkSel     string             `db:"link_selector"`
	TitleSel    string             `db:"title_selector"`
	DateSel     string             `db:"date_selector"`
	// Unsaved is how many of its entries are not in the library; set by
	// List only.
	Unsaved int `db:"unsaved"`
}

// Rule is how a site's posts are read; zero for feeds.
func (f Feed) Rule() Rule { return Rule{Link: f.LinkSel, Title: f.TitleSel, Date: f.DateSel} }

// Interval is how often it is checked.
func (f Feed) Interval() time.Duration {
	if f.Kind == KindSite {
		return SiteInterval
	}
	return Interval
}

// Tags returns the names in DefaultTags.
func (f Feed) Tags() []string {
	names, _ := article.ParseTags(f.DefaultTags)
	return names
}

const columns = `id, kind, url, title, site_url, save_all, default_tags, link_selector, title_selector, date_selector,
	etag, last_modified, fetch_error, error_count, last_fetched_at, 0 AS unsaved`

// Service follows feeds.
type Service struct {
	fetcher  *fetch.Fetcher
	articles *article.Service
	log      *slog.Logger
	now      func() time.Time
}

// New returns a Service that saves entries with articles.
func New(fetcher *fetch.Fetcher, articles *article.Service, log *slog.Logger, now func() time.Time) *Service {
	return &Service{fetcher: fetcher, articles: articles, log: log, now: now}
}

// Add follows the feed at rawURL, or the one the page at rawURL
// advertises, fetches its entries and returns its id. A feed the user
// already follows is not added twice. Invalid input and feeds that can't
// be fetched or read are a form.FieldErrors for field "url"; a page that
// advertises no feed is ErrNoFeed.
func (s *Service) Add(ctx context.Context, sc store.Scoped, rawURL string) (uuid.UUID, error) {
	u, err := fetch.ParseURL(rawURL)
	if err != nil || len(u.String()) > maxURLLen {
		return uuid.Nil, form.FieldErrors{"url": "feed.error.url"}
	}
	fctx, cancel := context.WithTimeout(ctx, fetchBudget)
	defer cancel()
	res, err := s.fetcher.Get(fctx, u.String(), fetch.Feed)
	if err != nil {
		return uuid.Nil, form.FieldErrors{"url": "feed.error.unreachable"}
	}
	if !isFeed(res.ContentType) {
		href := discover(res.Body, res.ContentType, res.URL)
		if href == "" {
			return uuid.Nil, ErrNoFeed
		}
		if res, err = s.fetcher.Get(fctx, href, fetch.Feed); err != nil {
			return uuid.Nil, form.FieldErrors{"url": "feed.error.unreachable"}
		}
	}
	doc, err := parse(res.Body, res.URL)
	if err != nil {
		return uuid.Nil, form.FieldErrors{"url": "feed.error.none"}
	}
	now := s.now()
	id := store.NewID()
	var added map[uuid.UUID]string
	var f Feed
	err = sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		if _, err := q.Exec(ctx, `INSERT INTO feeds (id, user_id, url, url_key, title, site_url, save_all, default_tags,
				etag, last_modified, fetch_error, error_count, last_fetched_at, next_fetch_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, '', ?, ?, '', 0, ?, ?, ?, ?)
			ON CONFLICT (user_id, url_key) DO NOTHING`,
			id, sc.UserID(), res.URL.String(), article.Key(res.URL), title(doc.Title, res.URL), doc.SiteURL, false,
			res.Validators.ETag, res.Validators.LastModified, store.T(now), store.T(now.Add(Interval)),
			store.T(now), store.T(now)); err != nil {
			return err
		}
		if err := q.Get(ctx, &f, `SELECT `+columns+` FROM feeds WHERE user_id = ? AND url_key = ?`,
			sc.UserID(), article.Key(res.URL)); err != nil {
			return err
		}
		added, err = article.AddEntries(ctx, q, sc.UserID(), f.ID, doc.Entries, now)
		return err
	})
	if err != nil {
		return uuid.Nil, fmt.Errorf("feed: add: %w", err)
	}
	return f.ID, s.saveAll(ctx, sc, f, added)
}

// isFeed reports whether a response is a feed rather than a page.
func isFeed(contentType string) bool {
	mt, _, _ := mime.ParseMediaType(contentType)
	return fetch.FeedType(mt)
}

// title is a feed's title, or its host when it has none.
func title(t string, u *url.URL) string {
	if t != "" {
		return t
	}
	return strings.TrimPrefix(u.Hostname(), "www.")
}

// Refresh checks a feed or site for new entries, adds them, prunes old
// unsaved ones and records when to check next. A failed check is recorded
// on the feed, not returned; the error is for storage failures.
func (s *Service) Refresh(ctx context.Context, sc store.Scoped, id uuid.UUID) error {
	f, err := Get(ctx, sc, id)
	if err != nil {
		return err
	}
	fctx, cancel := context.WithTimeout(ctx, fetchBudget)
	defer cancel()
	res, err := s.fetcher.GetIfChanged(fctx, f.URL, fetch.Feed, fetch.Validators{ETag: f.ETag, LastModified: f.LastMod})
	if errors.Is(err, fetch.ErrNotModified) {
		return s.record(ctx, sc, f, "", nil)
	}
	if err != nil {
		return s.record(ctx, sc, f, article.Classify(err), err)
	}
	doc, err := s.read(f, res)
	if err != nil {
		return s.record(ctx, sc, f, article.ErrNoArticle, err)
	}
	now := s.now()
	var added map[uuid.UUID]string
	err = sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		var err error
		if added, err = article.AddEntries(ctx, q, sc.UserID(), f.ID, doc.Entries, now); err != nil {
			return err
		}
		current := make([]string, 0, len(doc.Entries))
		for _, e := range doc.Entries {
			current = append(current, e.URL)
		}
		if err := article.PruneEntries(ctx, q, sc.UserID(), f.ID, current, now); err != nil {
			return err
		}
		_, err = q.Exec(ctx, `UPDATE feeds SET title = ?, site_url = ?, etag = ?, last_modified = ?, fetch_error = '',
				error_count = 0, last_fetched_at = ?, next_fetch_at = ?, updated_at = ?
			WHERE user_id = ? AND id = ?`,
			title(doc.Title, res.URL), doc.SiteURL, res.Validators.ETag, res.Validators.LastModified,
			store.T(now), store.T(now.Add(f.Interval())), store.T(now), sc.UserID(), f.ID)
		return err
	})
	if err != nil {
		return fmt.Errorf("feed: refresh: %w", err)
	}
	return s.saveAll(ctx, sc, f, added)
}

// errNoPosts means a site's rule found no posts on its list page.
var errNoPosts = errors.New("feed: rule finds no posts")

// read parses a fetched feed, or applies a site's rule to its list page.
func (s *Service) read(f Feed, res fetch.Result) (document, error) {
	if f.Kind != KindSite {
		if !isFeed(res.ContentType) {
			return document{}, errNotFeed
		}
		return parse(res.Body, res.URL)
	}
	c, err := f.Rule().compile()
	if err != nil {
		return document{}, err
	}
	p, err := parsePage(res, f.SiteURL)
	if err != nil {
		return document{}, err
	}
	doc := document{Title: f.Title, SiteURL: f.SiteURL, Entries: p.entries(c)}
	if len(doc.Entries) == 0 {
		return document{}, errNoPosts
	}
	return doc, nil
}

// record stores the outcome of a check that added nothing: code "" for an
// unchanged feed, else why it failed, with the wait backing off.
func (s *Service) record(ctx context.Context, sc store.Scoped, f Feed, code article.FetchError, cause error) error {
	now := s.now()
	errs := 0
	wait := f.Interval()
	if code != "" {
		errs = f.ErrorCount + 1
		wait = backoff(f.Interval(), errs)
		s.log.InfoContext(ctx, "feed check failed", slog.String("feed", f.ID.String()), slog.String("url", f.URL),
			slog.String("reason", string(code)), slog.Int("failures", errs), slog.Any("err", cause))
	}
	return sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		_, err := q.Exec(ctx, `UPDATE feeds SET fetch_error = ?, error_count = ?, last_fetched_at = ?, next_fetch_at = ?,
				updated_at = ?
			WHERE user_id = ? AND id = ?`,
			code, errs, store.T(now), store.T(now.Add(wait)), store.T(now), sc.UserID(), f.ID)
		if err != nil {
			return fmt.Errorf("feed: record check: %w", err)
		}
		return nil
	})
}

// backoff is the wait after n failed checks in a row of a source checked
// every interval.
func backoff(interval time.Duration, n int) time.Duration {
	wait := interval
	for range min(n, 10) {
		wait *= 2
	}
	return min(wait, MaxBackoff)
}

// saveAll saves new entries of a feed that saves every entry, with its
// default tags. Fetch failures are recorded on the articles.
func (s *Service) saveAll(ctx context.Context, sc store.Scoped, f Feed, added map[uuid.UUID]string) error {
	if !f.SaveAll {
		return nil
	}
	for _, link := range added {
		id, err := s.articles.Save(ctx, sc, link)
		if err != nil {
			return fmt.Errorf("feed: save entry: %w", err)
		}
		if err := article.Tag(ctx, sc, id, f.Tags(), s.now()); err != nil {
			return err
		}
	}
	return nil
}

// Get returns one of the user's feeds.
func Get(ctx context.Context, sc store.Scoped, id uuid.UUID) (Feed, error) {
	var f Feed
	err := sc.Read().Get(ctx, &f, `SELECT `+columns+` FROM feeds WHERE user_id = ? AND id = ?`, sc.UserID(), id)
	if errors.Is(err, sql.ErrNoRows) {
		return Feed{}, ErrNotFound
	}
	if err != nil {
		return Feed{}, fmt.Errorf("feed: get: %w", err)
	}
	return f, nil
}

// List returns the user's feeds by title, with how many entries of each
// are not in the library.
func List(ctx context.Context, sc store.Scoped) ([]Feed, error) {
	var out []Feed
	if err := sc.Read().Select(ctx, &out, `SELECT id, kind, url, title, site_url, save_all, default_tags, link_selector,
			title_selector, date_selector, etag, last_modified, fetch_error, error_count, last_fetched_at,
			(SELECT count(*) FROM articles a WHERE a.user_id = feeds.user_id AND a.feed_id = feeds.id
				AND a.saved_at IS NULL) AS unsaved
		FROM feeds WHERE user_id = ? ORDER BY lower(title), id`, sc.UserID()); err != nil {
		return nil, fmt.Errorf("feed: list: %w", err)
	}
	return out, nil
}

// Settings are what the user chooses per feed.
type Settings struct {
	SaveAll bool
	// Tags is a comma-separated list of tags for entries saved by SaveAll.
	Tags string
}

// Update changes a feed's settings. A bad tag list is a form.FieldErrors
// for field "tags".
func Update(ctx context.Context, sc store.Scoped, id uuid.UUID, set Settings, now time.Time) error {
	names, ok := article.ParseTags(set.Tags)
	if !ok {
		return form.FieldErrors{"tags": "feed.error.tags"}
	}
	return sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		res, err := q.Exec(ctx, `UPDATE feeds SET save_all = ?, default_tags = ?, updated_at = ? WHERE user_id = ? AND id = ?`,
			set.SaveAll, strings.Join(names, ", "), store.T(now), sc.UserID(), id)
		if err != nil {
			return fmt.Errorf("feed: update: %w", err)
		}
		if n, err := res.RowsAffected(); err == nil && n == 0 {
			return ErrNotFound
		}
		return err
	})
}

// Delete unfollows a feed. Its unsaved entries go; saved ones stay in the
// library.
func Delete(ctx context.Context, sc store.Scoped, id uuid.UUID) error {
	return sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		if err := article.DeleteEntries(ctx, q, sc.UserID(), id); err != nil {
			return err
		}
		res, err := q.Exec(ctx, `DELETE FROM feeds WHERE user_id = ? AND id = ?`, sc.UserID(), id)
		if err != nil {
			return fmt.Errorf("feed: delete: %w", err)
		}
		if n, err := res.RowsAffected(); err == nil && n == 0 {
			return ErrNotFound
		}
		return err
	})
}

// Due returns feeds of any user whose next check is due, soonest first.
func Due(ctx context.Context, sys store.System, now time.Time, limit int) ([]article.Due, error) {
	var out []article.Due
	if err := sys.Read().Select(ctx, &out, `SELECT id, user_id FROM feeds WHERE next_fetch_at <= ?
		ORDER BY next_fetch_at, id LIMIT ?`, store.T(now), limit); err != nil {
		return nil, fmt.Errorf("feed: due: %w", err)
	}
	return out, nil
}
