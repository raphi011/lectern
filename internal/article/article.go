// Package article saves links as articles and reads them back: SQL,
// validation, the fetch-and-extract pipeline and the files an article keeps
// under the data directory.
package article

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/raphi011/lectern/internal/extract"
	"github.com/raphi011/lectern/internal/fetch"
	"github.com/raphi011/lectern/internal/form"
	"github.com/raphi011/lectern/internal/store"
)

// maxURLLen bounds a saved link, in bytes.
const maxURLLen = 2048

// ErrNotFound means the user has no article with that id.
var ErrNotFound = errors.New("article: not found")

// Status is how far fetching an article got.
type Status string

// Statuses.
const (
	Pending Status = "pending"
	Done    Status = "done"
	Failed  Status = "failed"
)

// FetchError says why fetching failed, as stored in fetch_error.
type FetchError string

// Fetch errors.
const (
	ErrUnreachable FetchError = "unreachable" // network error or timeout
	ErrBlocked     FetchError = "blocked"     // not a public address
	ErrHTTPStatus  FetchError = "status"      // a status other than 200
	ErrNotPage     FetchError = "type"        // not an HTML page
	ErrTooLarge    FetchError = "size"        // over fetch.MaxPageBytes
	ErrNoArticle   FetchError = "content"     // nothing readable on the page
)

// Article is one saved link.
type Article struct {
	ID  uuid.UUID `db:"id"`
	URL string    `db:"url"`
	// FetchedURL is where the stored page came from, after redirects, or
	// "" when that is not known.
	FetchedURL  string      `db:"fetched_url"`
	Title       string      `db:"title"`
	Site        string      `db:"site"`
	Author      string      `db:"author"`
	PublishedAt *store.Time `db:"published_at"`
	Excerpt     string      `db:"excerpt"`
	Markdown    string      `db:"markdown"`
	WordCount   int         `db:"word_count"`
	FetchStatus Status      `db:"fetch_status"`
	FetchError  FetchError  `db:"fetch_error"`
	SavedAt     *store.Time `db:"saved_at"`
	ArchivedAt  *store.Time `db:"archived_at"`
	StarredAt   *store.Time `db:"starred_at"`
	// ReadingPosition is how far the user has read, in ten-thousandths of
	// the article's length.
	ReadingPosition int        `db:"reading_position"`
	CreatedAt       store.Time `db:"created_at"`
	UpdatedAt       store.Time `db:"updated_at"`
}

// Minutes is the reading time at 230 words a minute, at least one.
func (a Article) Minutes() int {
	return max(1, int(math.Round(float64(a.WordCount)/230)))
}

// Renderer loads a page in a browser and returns its HTML once its
// scripts have run.
type Renderer interface {
	Render(ctx context.Context, rawURL string) (fetch.Result, error)
}

// Service saves and fetches articles.
type Service struct {
	fetcher  *fetch.Fetcher
	renderer Renderer
	files    files
	log      *slog.Logger
	now      func() time.Time
}

// New returns a Service storing article files under dataDir. renderer may
// be nil: pages built by scripts then stay unreadable.
func New(fetcher *fetch.Fetcher, renderer Renderer, dataDir string, log *slog.Logger, now func() time.Time) *Service {
	return &Service{fetcher: fetcher, renderer: renderer, files: files{dir: dataDir}, log: log, now: now}
}

// Save adds rawURL to the user's library and fetches it, returning the
// article's id. A link already in the library is moved back to unread, and
// fetched again if fetching it failed before. A failed fetch is recorded on
// the article, not returned; the error is for invalid input
// (form.FieldErrors, field "url") and storage failures.
func (s *Service) Save(ctx context.Context, sc store.Scoped, rawURL string) (uuid.UUID, error) {
	return s.save(ctx, sc, rawURL, nil)
}

// SavePage is Save with the page's HTML as the user's browser has it,
// for sites that refuse lectern's own fetch. The page is extracted even
// when the link was saved before. Its images are still fetched by lectern.
// An empty or oversized page is invalid (form.FieldErrors, field "html").
func (s *Service) SavePage(ctx context.Context, sc store.Scoped, rawURL string, html []byte) (uuid.UUID, error) {
	if len(bytes.TrimSpace(html)) == 0 || len(html) > fetch.MaxPageBytes {
		return uuid.Nil, form.FieldErrors{"html": "article.error.html"}
	}
	return s.save(ctx, sc, rawURL, html)
}

// save is Save, extracting html instead of fetching when it is not nil.
func (s *Service) save(ctx context.Context, sc store.Scoped, rawURL string, html []byte) (uuid.UUID, error) {
	u, err := fetch.ParseURL(rawURL)
	if err != nil || len(u.String()) > maxURLLen {
		return uuid.Nil, form.FieldErrors{"url": "article.error.url"}
	}
	now := store.T(s.now())
	id := store.NewID()
	var status Status
	err = sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		// A concurrent save of the same link inserts nothing here and
		// finds the other's row below.
		if _, err := q.Exec(ctx, `INSERT INTO articles (id, short_id, user_id, url, url_key, title, site, author, excerpt, markdown,
				word_count, fetch_status, fetch_error, saved_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, '', '', '', 0, 'pending', '', ?, ?, ?)
			ON CONFLICT (user_id, url_key) DO NOTHING`,
			id, ShortID(id), sc.UserID(), u.String(), Key(u), u.String(), strings.TrimPrefix(u.Hostname(), "www."), now, now, now); err != nil {
			return err
		}
		if err := q.QueryRow(ctx, `SELECT id, fetch_status FROM articles WHERE user_id = ? AND url_key = ?`,
			sc.UserID(), Key(u)).Scan(&id, &status); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `UPDATE articles SET saved_at = ?, archived_at = NULL, updated_at = ?
			WHERE user_id = ? AND id = ?`, now, now, sc.UserID(), id)
		return err
	})
	if err != nil {
		return uuid.Nil, fmt.Errorf("article: save: %w", err)
	}
	if status != Done || html != nil {
		if err := s.fetch(ctx, sc, id, u.String(), html); err != nil {
			return uuid.Nil, err
		}
	}
	return id, nil
}

// Refetch fetches an article again, as after a failed fetch.
func (s *Service) Refetch(ctx context.Context, sc store.Scoped, id uuid.UUID) error {
	a, err := Get(ctx, sc, id)
	if err != nil {
		return err
	}
	return s.fetch(ctx, sc, id, a.URL, nil)
}

// ErrNoPage means an article has no stored page to extract again.
var ErrNoPage = errors.New("article: no stored page")

// ErrImagesLost means extracting an article again would show fewer images
// than it has, because some can no longer be fetched.
var ErrImagesLost = errors.New("article: images no longer available")

// Reextract replaces an article's text with a new extraction of its stored
// page, for when extraction got better. Title, author and the rest stay.
// The article is left as it is when that fails or would lose images.
func (s *Service) Reextract(ctx context.Context, sc store.Scoped, id uuid.UUID) error {
	a, err := Get(ctx, sc, id)
	if err != nil {
		return err
	}
	page, err := s.files.readHTML(sc.UserID(), id)
	if errors.Is(err, os.ErrNotExist) {
		return ErrNoPage
	}
	if err != nil {
		return fmt.Errorf("article: read page: %w", err)
	}
	// Relative links resolve against where the page came from. For pages
	// stored before that was kept, the address the page gives itself is
	// closer to it than the saved link when the link redirected.
	base := a.FetchedURL
	if base == "" {
		base = extract.Canonical(page)
	}
	u, err := fetch.ParseURL(base)
	if err != nil {
		if u, err = fetch.ParseURL(a.URL); err != nil {
			return fmt.Errorf("article: reextract: %w", err)
		}
	}
	// The stored bytes are as fetched, without the response's charset, or
	// UTF-8 from the user's browser whatever their meta tag says.
	contentType := "text/html"
	if utf8.Valid(page) {
		contentType = "text/html; charset=utf-8"
	}
	fctx, cancel := context.WithTimeout(ctx, fetchBudget)
	defer cancel()
	x, err := extract.Page(page, contentType, u, func(urls []string) map[string]string {
		return s.storeImages(fctx, sc.UserID(), urls)
	})
	if err != nil {
		return fmt.Errorf("article: reextract: %w", err)
	}
	const image = "](" + ImagePath
	if strings.Count(x.Markdown, image) < strings.Count(a.Markdown, image) {
		return ErrImagesLost
	}
	return sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		_, err := q.Exec(ctx, `UPDATE articles SET markdown = ?, word_count = ?, updated_at = ? WHERE user_id = ? AND id = ?`,
			x.Markdown, x.WordCount, store.T(s.now()), sc.UserID(), id)
		if err != nil {
			return fmt.Errorf("article: reextract: %w", err)
		}
		return nil
	})
}

// Get returns one of the user's articles.
func Get(ctx context.Context, sc store.Scoped, id uuid.UUID) (Article, error) {
	var a Article
	err := sc.Read().Get(ctx, &a, `SELECT `+columns+` FROM articles WHERE user_id = ? AND id = ?`, sc.UserID(), id)
	if errors.Is(err, sql.ErrNoRows) {
		return Article{}, ErrNotFound
	}
	if err != nil {
		return Article{}, fmt.Errorf("article: get: %w", err)
	}
	return a, nil
}

const columns = `id, url, fetched_url, title, site, author, published_at, excerpt, markdown, word_count, fetch_status, fetch_error,
	saved_at, archived_at, starred_at, reading_position, created_at, updated_at`

// SetArchived archives or unarchives an article.
func SetArchived(ctx context.Context, sc store.Scoped, id uuid.UUID, on bool, now time.Time) error {
	return setFlag(ctx, sc, id, "archived_at", on, now)
}

// SetStarred stars or unstars an article.
func SetStarred(ctx context.Context, sc store.Scoped, id uuid.UUID, on bool, now time.Time) error {
	return setFlag(ctx, sc, id, "starred_at", on, now)
}

// Delete removes an article for good: its text, tags, stored page and the
// images no other article of the user shows (images are stored once per
// content, so two articles with the same picture share a file). An article
// of a feed the user still follows stays as an archived entry without text,
// as the feed would otherwise bring it back as a new one.
func (s *Service) Delete(ctx context.Context, sc store.Scoped, id uuid.UUID) error {
	now := store.T(s.now())
	var unused []string
	err := sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		var markdown string
		err := q.QueryRow(ctx, `SELECT markdown FROM articles WHERE user_id = ? AND id = ?`, sc.UserID(), id).Scan(&markdown)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := deleteRow(ctx, q, sc.UserID(), id, now); err != nil {
			return err
		}
		images := imageRef.FindAllString(markdown, -1)
		slices.Sort(images)
		unused = unused[:0] // the transaction may run again
		for _, ref := range slices.Compact(images) {
			var n int
			if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM articles WHERE user_id = ? AND markdown LIKE ?`,
				sc.UserID(), "%"+ref+"%"); err != nil {
				return err
			}
			if n == 0 {
				unused = append(unused, strings.TrimPrefix(ref, ImagePath))
			}
		}
		return nil
	})
	if errors.Is(err, ErrNotFound) {
		return err
	}
	if err != nil {
		return fmt.Errorf("article: delete: %w", err)
	}
	if err := s.files.removeHTML(sc.UserID(), id); err != nil {
		return fmt.Errorf("article: delete page: %w", err)
	}
	// An article saved at this very moment with one of these images would
	// lose it; fetching it again brings the image back.
	for _, name := range unused {
		if err := s.files.removeImage(sc.UserID(), name); err != nil {
			return fmt.Errorf("article: delete image: %w", err)
		}
	}
	return nil
}

// deleteRow deletes an article's row, or empties it when it is a feed's.
func deleteRow(ctx context.Context, q store.Querier, user, id uuid.UUID, now store.Time) error {
	res, err := q.Exec(ctx, `UPDATE articles SET saved_at = NULL, archived_at = COALESCE(archived_at, ?),
				starred_at = NULL, opened_at = NULL, author = '', fetched_url = '', markdown = '', word_count = 0,
				reading_position = 0, fetch_status = 'pending', fetch_error = '', updated_at = ?
			WHERE user_id = ? AND id = ? AND feed_id IS NOT NULL`, now, now, user, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n > 0 {
		_, err = q.Exec(ctx, `DELETE FROM article_tags WHERE user_id = ? AND article_id = ?`, user, id)
		return err
	}
	_, err = q.Exec(ctx, `DELETE FROM articles WHERE user_id = ? AND id = ?`, user, id)
	return err
}

// MaxPosition is the reading position at the end of an article.
const MaxPosition = 10000

// ErrBadPosition is returned for a reading position outside 0 to
// MaxPosition.
var ErrBadPosition = errors.New("article: reading position out of range")

// SetReadingPosition records how far the user has read. It leaves
// updated_at alone: reading is not a change to the article.
func SetReadingPosition(ctx context.Context, sc store.Scoped, id uuid.UUID, position int) error {
	if position < 0 || position > MaxPosition {
		return ErrBadPosition
	}
	return sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		res, err := q.Exec(ctx, `UPDATE articles SET reading_position = ? WHERE user_id = ? AND id = ?`,
			position, sc.UserID(), id)
		if err != nil {
			return fmt.Errorf("article: set reading position: %w", err)
		}
		if n, err := res.RowsAffected(); err == nil && n == 0 {
			return ErrNotFound
		}
		return err
	})
}

// setFlag sets a timestamp column to now, or clears it. column is one of
// the two constants above, never input.
func setFlag(ctx context.Context, sc store.Scoped, id uuid.UUID, column string, on bool, now time.Time) error {
	var at *store.Time
	if on {
		t := store.T(now)
		at = &t
	}
	return sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		res, err := q.Exec(ctx, `UPDATE articles SET `+column+` = ?, updated_at = ? WHERE user_id = ? AND id = ?`,
			at, store.T(now), sc.UserID(), id)
		if err != nil {
			return fmt.Errorf("article: set %s: %w", column, err)
		}
		if n, err := res.RowsAffected(); err == nil && n == 0 {
			return ErrNotFound
		}
		return err
	})
}

// Key normalises a link for spotting duplicates: scheme and host in
// lower case, no default port, fragment or tracking parameters, and "/"
// for an empty path.
func Key(u *url.URL) string {
	k := *u
	k.Scheme = strings.ToLower(k.Scheme)
	host := strings.ToLower(k.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]" // IPv6 literal
	}
	defaultPort := map[string]string{"http": "80", "https": "443"}[k.Scheme]
	if p := k.Port(); p != "" && p != defaultPort {
		host += ":" + p
	}
	k.Host = host
	k.Fragment, k.RawFragment = "", ""
	if k.Path == "" {
		k.Path = "/"
	}
	q := k.Query()
	for name := range q {
		if strings.HasPrefix(name, "utm_") || name == "fbclid" || name == "gclid" {
			q.Del(name)
		}
	}
	k.RawQuery = q.Encode()
	return k.String()
}
