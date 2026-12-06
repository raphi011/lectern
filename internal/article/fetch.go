package article

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/raphi011/lectern/internal/extract"
	"github.com/raphi011/lectern/internal/fetch"
	"github.com/raphi011/lectern/internal/store"
)

const (
	// fetchBudget bounds fetching a page and its images. Saving runs in
	// the request for now, so it must stay well under the server's write
	// timeout.
	fetchBudget = 25 * time.Second
	// maxImages and imageWorkers bound the images stored per article and
	// fetched at once.
	maxImages    = 100
	imageWorkers = 4
)

// fetch gets the page at rawURL, extracts the article, stores its images
// and the page, and records the result on the article. Fetch failures are
// recorded, not returned. A non-nil html is the page as the user's browser
// had it, used instead of fetching. A fetched page with nothing to extract
// is loaded again in the renderer, if there is one, for pages built by
// scripts.
func (s *Service) fetch(ctx context.Context, sc store.Scoped, id uuid.UUID, rawURL string, html []byte) error {
	fctx, cancel := context.WithTimeout(ctx, fetchBudget)
	defer cancel()

	images := func(urls []string) map[string]string { return s.storeImages(fctx, sc.UserID(), urls) }
	var page fetch.Result
	var err error
	if html != nil {
		u, _ := fetch.ParseURL(rawURL) // validated by save
		page = fetch.Result{URL: u, ContentType: "text/html; charset=utf-8", Body: html}
	} else if page, err = s.fetcher.Get(fctx, rawURL, fetch.Page); err != nil {
		return s.failed(ctx, sc, id, rawURL, err)
	}
	a, err := extract.Page(page.Body, page.ContentType, page.URL, images)
	if errors.Is(err, extract.ErrNoContent) && html == nil && s.renderer != nil {
		rendered, rerr := s.renderer.Render(fctx, page.URL.String())
		if rerr != nil {
			s.log.InfoContext(ctx, "article render failed", slog.String("url", rawURL), slog.Any("err", rerr))
		} else {
			page = rendered
			a, err = extract.Page(page.Body, page.ContentType, page.URL, images)
		}
	}
	if err != nil {
		return s.failed(ctx, sc, id, rawURL, err)
	}
	if err := s.files.writeHTML(sc.UserID(), id, page.Body); err != nil {
		return fmt.Errorf("article: store page: %w", err)
	}

	// A page from the user's browser came from wherever their browser was.
	fetched := ""
	if html == nil {
		fetched = page.URL.String()
	}
	var published *store.Time
	if a.Published != nil {
		t := store.T(*a.Published)
		published = &t
	}
	now := store.T(s.now())
	return sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		_, err := q.Exec(ctx, `UPDATE articles SET title = ?, site = ?, author = ?, published_at = COALESCE(?, published_at), excerpt = ?,
				markdown = ?, word_count = ?, fetch_status = 'done', fetch_error = '', fetched_url = ?, updated_at = ?
			WHERE user_id = ? AND id = ?`,
			a.Title, a.Site, a.Author, published, a.Excerpt, a.Markdown, a.WordCount, fetched, now, sc.UserID(), id)
		if err != nil {
			return fmt.Errorf("article: record fetch: %w", err)
		}
		return nil
	})
}

// failed records why fetching an article failed.
func (s *Service) failed(ctx context.Context, sc store.Scoped, id uuid.UUID, rawURL string, cause error) error {
	code := Classify(cause)
	s.log.InfoContext(ctx, "article fetch failed", slog.String("article", id.String()),
		slog.String("url", rawURL), slog.String("reason", string(code)), slog.Any("err", cause))
	return sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		_, err := q.Exec(ctx, `UPDATE articles SET fetch_status = 'failed', fetch_error = ?, updated_at = ?
			WHERE user_id = ? AND id = ?`, code, store.T(s.now()), sc.UserID(), id)
		if err != nil {
			return fmt.Errorf("article: record failed fetch: %w", err)
		}
		return nil
	})
}

// Classify says why a fetch failed, as stored in fetch_error.
func Classify(err error) FetchError {
	var status *fetch.StatusError
	switch {
	case errors.Is(err, fetch.ErrBlockedAddress), errors.Is(err, fetch.ErrBadURL):
		return ErrBlocked
	case errors.As(err, &status):
		return ErrHTTPStatus
	case errors.Is(err, fetch.ErrContentType):
		return ErrNotPage
	case errors.Is(err, fetch.ErrTooLarge):
		return ErrTooLarge
	case errors.Is(err, extract.ErrNoContent):
		return ErrNoArticle
	}
	return ErrUnreachable
}

// storeImages fetches and stores the images at urls, a few at a time, and
// returns the src each stored one is served at. Images that fail are left
// out; the article is shown without them.
func (s *Service) storeImages(ctx context.Context, user uuid.UUID, urls []string) map[string]string {
	urls = urls[:min(len(urls), maxImages)]
	out := make(map[string]string, len(urls))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, imageWorkers)
	for _, u := range urls {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			res, err := s.fetcher.Get(ctx, u, fetch.Image)
			if err != nil {
				s.log.DebugContext(ctx, "article image skipped", slog.String("url", u), slog.Any("err", err))
				return
			}
			name, err := s.files.saveImage(user, res.ContentType, res.Body)
			if err != nil {
				s.log.WarnContext(ctx, "article image not stored", slog.String("url", u), slog.Any("err", err))
				return
			}
			mu.Lock()
			out[u] = ImagePath + name
			mu.Unlock()
		})
	}
	wg.Wait()
	return out
}
