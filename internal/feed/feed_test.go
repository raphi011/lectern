package feed_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/feed"
	"github.com/raphi011/lectern/internal/fetch"
	"github.com/raphi011/lectern/internal/form"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/store/storetest"
)

const post = `<html><head><title>Post</title></head><body><article><h1>Post</h1>
<p>A test that never fails tells you nothing, and a test that fails at random tells you less than nothing, because it teaches everyone to ignore red builds.</p>
<p>Write the test that fails for the reason you care about, watch it fail, and only then make it pass. It takes a minute and saves an afternoon.</p>
</article></body></html>`

// blog serves an RSS feed of its posts at /feed.xml, a page advertising it
// at /, and the posts themselves. It answers 304 to a matching ETag.
type blog struct {
	*httptest.Server
	mu    sync.Mutex
	posts []string // paths, newest first
	dates map[string]time.Time
	feeds atomic.Int32 // feed requests answered with a body
	down  atomic.Bool
}

func newBlog(t *testing.T) *blog {
	t.Helper()
	b := &blog{dates: map[string]time.Time{}}
	b.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case b.down.Load():
			http.Error(w, "down", http.StatusBadGateway)
		case r.URL.Path == "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, `<html><head><link rel="alternate" type="application/rss+xml" href="/feed.xml"></head><body>Blog</body></html>`)
		case r.URL.Path == "/feed.xml":
			doc, etag := b.feed()
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			b.feeds.Add(1)
			w.Header().Set("Content-Type", "application/rss+xml")
			w.Header().Set("ETag", etag)
			_, _ = io.WriteString(w, doc)
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, post)
		}
	}))
	t.Cleanup(b.Close)
	return b
}

func (b *blog) publish(path string, at time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.posts = append([]string{path}, b.posts...)
	b.dates[path] = at
}

func (b *blog) unlist(path string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, p := range b.posts {
		if p == path {
			b.posts = append(b.posts[:i], b.posts[i+1:]...)
		}
	}
}

func (b *blog) feed() (doc, etag string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var items bytes.Buffer
	for _, p := range b.posts {
		fmt.Fprintf(&items, "<item><title>Post %s</title><link>%s%s</link><pubDate>%s</pubDate></item>",
			p, b.URL, p, b.dates[p].Format(time.RFC1123Z))
	}
	return `<rss version="2.0"><channel><title>The blog</title><link>` + b.URL + `/</link>` + items.String() + `</channel></rss>`,
		fmt.Sprintf(`"%d"`, len(b.posts)*1000+len(items.String()))
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newService(t *testing.T, c *clock) *feed.Service {
	t.Helper()
	f := fetch.New().AllowForTest(func(ap netip.AddrPort) bool { return ap.Addr().IsLoopback() }, 0)
	log := slog.New(slog.DiscardHandler)
	return feed.New(f, article.New(f, t.TempDir(), log, c.Now), log, c.Now)
}

func TestFollowAndRefresh(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		c := &clock{now: time.Now()}
		svc := newService(t, c)
		b := newBlog(t)
		sc := db.ScopeFor(storetest.NewUser(t, db, "anna"))

		b.publish("/old", c.now.Add(-40*24*time.Hour))
		b.publish("/one", c.now.Add(-2*time.Hour))

		var fe form.FieldErrors
		if _, err := svc.Add(ctx, sc, "nope"); !errors.As(err, &fe) || fe["url"] == "" {
			t.Errorf("Add(nope) = %v, want a url error", err)
		}
		if _, err := svc.Add(ctx, sc, b.URL+"/a-post"); !errors.Is(err, feed.ErrNoFeed) {
			t.Errorf("Add(page without a feed) = %v, want ErrNoFeed", err)
		}

		// The page advertises the feed; the old post is outside the window.
		id, err := svc.Add(ctx, sc, b.URL+"/")
		if err != nil {
			t.Fatal(err)
		}
		f, err := feed.Get(ctx, sc, id)
		if err != nil {
			t.Fatal(err)
		}
		if f.Title != "The blog" || f.URL != b.URL+"/feed.xml" || f.LastFetched == nil {
			t.Errorf("feed = %+v", f)
		}
		if again, err := svc.Add(ctx, sc, b.URL+"/feed.xml"); err != nil || again != id {
			t.Errorf("adding it again = %v, %v; want the same feed", again, err)
		}
		titles := func() []string {
			entries, err := article.FeedEntries(ctx, sc, id)
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, e := range entries {
				s := e.Title
				if e.SavedAt != nil {
					s += " (saved)"
				}
				out = append(out, s)
			}
			return out
		}
		if got := strings.Join(titles(), ", "); got != "Post /one" {
			t.Fatalf("entries = %s", got)
		}

		// Not due yet; then due, unchanged (304).
		if due, _ := feed.Due(ctx, db.System(), c.Now(), 10); len(due) != 0 {
			t.Errorf("due right after adding: %v", due)
		}
		c.add(feed.Interval)
		if due, _ := feed.Due(ctx, db.System(), c.Now(), 10); len(due) != 1 || due[0].ID != id {
			t.Errorf("due after an hour = %v", due)
		}
		fetched := b.feeds.Load()
		if err := svc.Refresh(ctx, sc, id); err != nil {
			t.Fatal(err)
		}
		if b.feeds.Load() != fetched {
			t.Error("unchanged feed was sent again; want a conditional request")
		}

		// Save every entry with tags: a new post lands in the library.
		if err := feed.Update(ctx, sc, id, feed.Settings{SaveAll: true, Tags: "go, Go , testing"}, c.Now()); err != nil {
			t.Fatal(err)
		}
		if err := feed.Update(ctx, sc, id, feed.Settings{Tags: strings.Repeat("x", 65)}, c.Now()); !errors.As(err, &fe) {
			t.Errorf("long tag = %v", err)
		}
		b.publish("/two", c.Now())
		if err := svc.Refresh(ctx, sc, id); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(titles(), ", "); got != "Post (saved), Post /one" {
			t.Errorf("entries = %s", got)
		}
		saved, _, _ := article.List(ctx, sc, article.Unread, "testing", "")
		if len(saved) != 1 {
			t.Fatalf("tagged saved articles = %d", len(saved))
		}
		if tags, _ := article.Tags(ctx, sc, saved[0].ID); strings.Join(tags, ",") != "go,testing" {
			t.Errorf("tags = %v", tags)
		}

		// Failures back off.
		b.down.Store(true)
		c.add(feed.Interval)
		if err := svc.Refresh(ctx, sc, id); err != nil {
			t.Fatal(err)
		}
		f, _ = feed.Get(ctx, sc, id)
		if f.FetchError != article.ErrHTTPStatus || f.ErrorCount != 1 {
			t.Errorf("after a failure = %+v", f)
		}
		if due, _ := feed.Due(ctx, db.System(), c.Now().Add(feed.Interval), 10); len(due) != 0 {
			t.Error("failing feed due again after an hour; want backoff")
		}
		b.down.Store(false)

		// Entries go after 30 days once the feed stops listing them; saved
		// ones stay.
		c.add(article.EntryRetention + time.Hour)
		if err := svc.Refresh(ctx, sc, id); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(titles(), ", "); got != "Post (saved), Post /one" {
			t.Errorf("entries still listed = %s", got)
		}
		b.unlist("/one")
		if err := svc.Refresh(ctx, sc, id); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(titles(), ", "); got != "Post (saved)" {
			t.Errorf("entries after pruning = %s", got)
		}

		// Another user sees none of it.
		ben := db.ScopeFor(storetest.NewUser(t, db, "ben"))
		if _, err := feed.Get(ctx, ben, id); !errors.Is(err, feed.ErrNotFound) {
			t.Errorf("other user's Get = %v", err)
		}
		if err := feed.Delete(ctx, ben, id); !errors.Is(err, feed.ErrNotFound) {
			t.Errorf("other user's Delete = %v", err)
		}

		// Unfollowing keeps saved articles.
		if err := feed.Delete(ctx, sc, id); err != nil {
			t.Fatal(err)
		}
		if got, _, _ := article.List(ctx, sc, article.Unread, "", ""); len(got) != 1 {
			t.Errorf("library after unfollowing = %d articles", len(got))
		}
	})
}

func TestOPML(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		sc := db.ScopeFor(storetest.NewUser(t, db, "anna"))
		in := `<?xml version="1.0"?><opml version="1.0"><head><title>Mine</title></head><body>
<outline text="Tech"><outline text="Go blog" type="rss" xmlUrl="https://go.dev/blog/feed.atom" htmlUrl="https://go.dev/blog"/>
<outline text="Bad" xmlUrl="javascript:alert(1)"/></outline>
<outline title="Simon" text="simonwillison" xmlUrl="https://simonwillison.net/atom/everything/"/></body></opml>`
		subs, err := feed.ParseOPML(strings.NewReader(in))
		if err != nil || len(subs) != 3 {
			t.Fatalf("ParseOPML = %v, %v", subs, err)
		}
		if n, err := feed.Import(ctx, sc, subs, time.Now()); err != nil || n != 2 {
			t.Fatalf("Import = %d, %v", n, err)
		}
		if n, _ := feed.Import(ctx, sc, subs, time.Now()); n != 0 {
			t.Errorf("importing again added %d", n)
		}
		if due, _ := feed.Due(ctx, db.System(), time.Now(), 10); len(due) != 2 {
			t.Errorf("imported feeds due = %d, want 2", len(due))
		}
		var out bytes.Buffer
		if err := feed.WriteOPML(ctx, sc, &out); err != nil {
			t.Fatal(err)
		}
		back, err := feed.ParseOPML(&out)
		if err != nil || len(back) != 2 || back[0].Title != "Go blog" || back[1].URL != "https://simonwillison.net/atom/everything/" {
			t.Errorf("round trip = %+v, %v\n%s", back, err, out.String())
		}
		if _, err := feed.ParseOPML(strings.NewReader("garbage")); err == nil {
			t.Error("garbage parsed")
		}
	})
}
