package jobs

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/feed"
	"github.com/raphi011/lectern/internal/fetch"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/store/storetest"
)

const post = `<html><head><title>Post</title></head><body><article><h1>Post</h1>
<p>A test that never fails tells you nothing, and a test that fails at random tells you less than nothing, because it teaches everyone to ignore red builds.</p>
<p>Write the test that fails for the reason you care about, watch it fail, and only then make it pass. It takes a minute and saves an afternoon.</p>
</article></body></html>`

func TestRunner(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		var site *httptest.Server
		site = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/feed.xml" {
				w.Header().Set("Content-Type", "application/rss+xml")
				_, _ = io.WriteString(w, `<rss><channel><title>Imported</title><item><title>Hi</title><link>`+site.URL+`/hi</link></item></channel></rss>`)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, post)
		}))
		t.Cleanup(site.Close)

		now := time.Now()
		clock := func() time.Time { return now }
		f := fetch.New().AllowForTest(func(ap netip.AddrPort) bool { return ap.Addr().IsLoopback() }, 0)
		log := slog.New(slog.DiscardHandler)
		articles := article.New(f, nil, t.TempDir(), log, clock)
		r := New(db, articles, feed.New(f, articles, log, clock), log, clock)
		r.gap = time.Millisecond

		// Two users, an imported feed and an imported link each.
		var users []store.Scoped
		for _, name := range []string{"anna", "ben"} {
			sc := db.ScopeFor(storetest.NewUser(t, db, name))
			users = append(users, sc)
			if _, err := feed.Import(ctx, sc, []feed.Subscription{{URL: site.URL + "/feed.xml"}}, now); err != nil {
				t.Fatal(err)
			}
			if _, err := article.Import(ctx, sc, []article.Imported{{URL: site.URL + "/saved"}}, now.Add(-time.Hour)); err != nil {
				t.Fatal(err)
			}
		}

		r.PollFeeds(ctx)
		if due, _ := feed.Due(ctx, db.System(), now, 10); len(due) != 0 {
			t.Errorf("feeds still due after polling: %v", due)
		}
		r.FetchWaiting(ctx)
		if due, _ := article.AwaitingFetch(ctx, db.System(), now, 10); len(due) != 0 {
			t.Errorf("articles still waiting: %v", due)
		}
		for _, sc := range users {
			if feeds, _ := feed.List(ctx, sc); len(feeds) != 1 || feeds[0].Title != "Imported" || feeds[0].Open != 1 {
				t.Errorf("polled feed = %+v", feeds)
			}
			if saved, _, _ := article.List(ctx, sc, article.Unread, "", ""); len(saved) != 1 || saved[0].FetchStatus != article.Done {
				t.Errorf("imported article = %+v", saved)
			}
		}
	})
}
