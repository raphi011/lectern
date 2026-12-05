// Package jobs runs the background work: polling feeds and fetching saved
// articles that are still waiting, as after an import. It runs in-process
// on one replica.
package jobs

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/feed"
	"github.com/raphi011/lectern/internal/store"
)

const (
	// tick is how often each loop looks for due work.
	tick = time.Minute
	// feedBatch feeds are checked per tick, feedWorkers at once.
	feedBatch   = 100
	feedWorkers = 4
	// fetchBatch waiting articles are fetched per tick, one every
	// fetchGap, so an import does not hammer anyone.
	fetchBatch = 25
	fetchGap   = 2 * time.Second
	// settle leaves a just-saved article to the request fetching it.
	settle = time.Minute
)

// Runner runs the background loops.
type Runner struct {
	db       *store.DB
	articles *article.Service
	feeds    *feed.Service
	log      *slog.Logger
	now      func() time.Time
	// gap is fetchGap; tests shorten it.
	gap time.Duration
}

// New returns a Runner.
func New(db *store.DB, articles *article.Service, feeds *feed.Service, log *slog.Logger, now func() time.Time) *Runner {
	return &Runner{db: db, articles: articles, feeds: feeds, log: log, now: now, gap: fetchGap}
}

// Run runs the loops until ctx ends.
func (r *Runner) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Go(func() { every(ctx, r.PollFeeds) })
	wg.Go(func() { every(ctx, r.FetchWaiting) })
	wg.Wait()
}

// every calls fn now and then every tick until ctx ends.
func every(ctx context.Context, fn func(context.Context)) {
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		fn(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// PollFeeds checks the feeds that are due.
func (r *Runner) PollFeeds(ctx context.Context) {
	due, err := feed.Due(ctx, r.db.System(), r.now(), feedBatch)
	if err != nil {
		r.log.ErrorContext(ctx, "jobs: find due feeds", slog.Any("err", err))
		return
	}
	work := make(chan article.Due)
	var wg sync.WaitGroup
	for range min(feedWorkers, len(due)) {
		wg.Go(func() {
			for d := range work {
				if err := r.feeds.Refresh(ctx, r.db.ScopeFor(d.UserID), d.ID); err != nil && ctx.Err() == nil {
					r.log.ErrorContext(ctx, "jobs: refresh feed", slog.String("feed", d.ID.String()), slog.Any("err", err))
				}
			}
		})
	}
	for _, d := range due {
		if ctx.Err() != nil {
			break
		}
		work <- d
	}
	close(work)
	wg.Wait()
}

// FetchWaiting fetches saved articles still waiting for their first fetch,
// one at a time with a gap between.
func (r *Runner) FetchWaiting(ctx context.Context) {
	due, err := article.AwaitingFetch(ctx, r.db.System(), r.now().Add(-settle), fetchBatch)
	if err != nil {
		r.log.ErrorContext(ctx, "jobs: find waiting articles", slog.Any("err", err))
		return
	}
	for i, d := range due {
		if i > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(r.gap):
			}
		}
		if err := r.articles.Refetch(ctx, r.db.ScopeFor(d.UserID), d.ID); err != nil && ctx.Err() == nil {
			r.log.ErrorContext(ctx, "jobs: fetch article", slog.String("article", d.ID.String()), slog.Any("err", err))
		}
	}
}
