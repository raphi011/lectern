package feed_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/feed"
	"github.com/raphi011/lectern/internal/form"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/store/storetest"
)

// site serves a blog without a feed: a list page of post cards at /blog,
// with menus around it, and the posts.
type site struct {
	*httptest.Server
	mu    sync.Mutex
	cards []string
}

func newSite(t *testing.T) *site {
	t.Helper()
	s := &site{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/blog":
			s.mu.Lock()
			cards := strings.Join(s.cards, "\n")
			s.mu.Unlock()
			_, _ = io.WriteString(w, `<html><head><title>Engineering blog</title></head><body>
<header><nav><a href="/">Home</a><a href="/about">About</a><a href="/jobs">Jobs</a><a href="/press">Press</a></nav></header>
<main><div class="posts">`+cards+`</div>
<p class="pager"><a href="/blog?page=2">2</a><a href="/blog?page=3">3</a><a href="/blog?page=4">4</a></p></main>
<footer><a href="/privacy">Privacy</a><a href="/terms">Terms</a><a href="/cookies">Cookies</a></footer></body></html>`)
		case "/sitemap.xml":
			http.NotFound(w, r)
		default:
			_, _ = io.WriteString(w, post)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *site) publish(slug, title string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cards = append([]string{fmt.Sprintf(`<article class="card"><a href="/blog/%s"><img src="/x.png" alt=""></a>
<h2><a href="/blog/%[1]s#top">%s</a></h2><time datetime="%s">%s</time></article>`,
		slug, title, at.Format(time.RFC3339), at.Format("Jan 2"))}, s.cards...)
}

func TestSiteWithoutFeed(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		c := &clock{now: time.Now()}
		svc := newService(t, c)
		s := newSite(t)
		sc := db.ScopeFor(storetest.NewUser(t, db, "anna"))

		s.publish("old", "How we moved off the monolith", c.now.Add(-72*time.Hour))
		s.publish("mid", "Network isolation for every service", c.now.Add(-48*time.Hour))
		s.publish("new", "Running migrations across many services", c.now.Add(-24*time.Hour))

		pv, err := svc.Preview(ctx, s.URL+"/blog", "", feed.Rule{})
		if err != nil {
			t.Fatal(err)
		}
		want := feed.Rule{Link: "h2 a", Date: "time"}
		if pv.Found != feed.StepList || pv.Rule != want || pv.List != s.URL+"/blog" || pv.Title != "Engineering blog" || pv.Feed != "" {
			t.Fatalf("preview = %+v", pv)
		}
		if got := entryTitles(pv.Entries); got != "Running migrations across many services, Network isolation for every service, How we moved off the monolith" {
			t.Errorf("preview entries = %s", got)
		}
		if pv.Entries[0].URL != s.URL+"/blog/new" {
			t.Errorf("entry url = %q, want no fragment", pv.Entries[0].URL)
		}

		// The user's own rule: a bad selector, then one that finds nothing.
		var fe form.FieldErrors
		if _, err := svc.Preview(ctx, s.URL+"/blog", s.URL+"/blog", feed.Rule{Link: "a[", Date: "time"}); !errors.As(err, &fe) || fe["link_selector"] == "" {
			t.Errorf("bad selector = %v", err)
		}
		if _, err := svc.AddSite(ctx, sc, feed.Site{URL: s.URL + "/blog", List: s.URL + "/blog", Rule: feed.Rule{Link: "h5 a"}}); !errors.As(err, &fe) || fe["link_selector"] == "" {
			t.Errorf("rule finding nothing = %v", err)
		}

		id, err := svc.AddSite(ctx, sc, feed.Site{URL: pv.URL, List: pv.List, Title: pv.Title, Rule: pv.Rule})
		if err != nil {
			t.Fatal(err)
		}
		f, err := feed.Get(ctx, sc, id)
		if err != nil {
			t.Fatal(err)
		}
		if f.Kind != feed.KindSite || f.Title != "Engineering blog" || f.Rule() != want || f.Interval() != feed.SiteInterval {
			t.Errorf("site = %+v", f)
		}
		entries, _, err := article.FeedEntries(ctx, sc, id, true, "")
		if err != nil || len(entries) != 3 {
			t.Fatalf("entries = %d, %v", len(entries), err)
		}

		// Checked every six hours; a new post shows up.
		c.add(feed.Interval)
		if due, _ := feed.Due(ctx, db.System(), c.Now(), 10); len(due) != 0 {
			t.Errorf("site due after an hour: %v", due)
		}
		c.add(feed.SiteInterval)
		s.publish("newest", "Our on-call handbook", c.Now())
		if due, _ := feed.Due(ctx, db.System(), c.Now(), 10); len(due) != 1 {
			t.Fatalf("due = %v", due)
		}
		if err := svc.Refresh(ctx, sc, id); err != nil {
			t.Fatal(err)
		}
		entries, _, _ = article.FeedEntries(ctx, sc, id, true, "")
		if len(entries) != 4 || entries[0].Title != "Our on-call handbook" {
			t.Errorf("after refresh: %d entries, first %q", len(entries), entries[0].Title)
		}

		// A redesign that breaks the rule is a failed check.
		s.mu.Lock()
		s.cards = nil
		s.mu.Unlock()
		if err := svc.Refresh(ctx, sc, id); err != nil {
			t.Fatal(err)
		}
		if f, _ := feed.Get(ctx, sc, id); f.FetchError != article.ErrNoArticle || f.ErrorCount != 1 {
			t.Errorf("broken rule recorded as %q, %d", f.FetchError, f.ErrorCount)
		}

		// Without dates, entries keep the order of the page.
		ben := db.ScopeFor(storetest.NewUser(t, db, "ben"))
		s.publish("mid", "Network isolation for every service", c.now.Add(-48*time.Hour))
		s.publish("new", "Running migrations across many services", c.now.Add(-24*time.Hour))
		undated, err := svc.AddSite(ctx, ben, feed.Site{URL: pv.URL, List: pv.List, Rule: feed.Rule{Link: "h2 a"}})
		if err != nil {
			t.Fatal(err)
		}
		entries, _, _ = article.FeedEntries(ctx, ben, undated, true, "")
		if len(entries) != 2 || entries[0].Title != "Running migrations across many services" {
			t.Errorf("undated entries out of page order: %+v", entries)
		}

		// Editing the rule to read dates fills them in on stored entries.
		var fe2 form.FieldErrors
		if err := svc.UpdateRule(ctx, ben, undated, pv.List, feed.Rule{Link: "h5 a"}); !errors.As(err, &fe2) || fe2["link_selector"] == "" {
			t.Errorf("rule finding nothing = %v", err)
		}
		if err := svc.UpdateRule(ctx, ben, id, pv.List, feed.Rule{Link: "h2 a"}); !errors.Is(err, feed.ErrNotFound) {
			t.Errorf("other user's site = %v", err)
		}
		if err := svc.UpdateRule(ctx, ben, undated, pv.List, feed.Rule{Link: "h2 a", Date: "time"}); err != nil {
			t.Fatal(err)
		}
		if f, _ := feed.Get(ctx, ben, undated); f.Rule().Date != "time" {
			t.Errorf("rule = %+v", f.Rule())
		}
		entries, _, _ = article.FeedEntries(ctx, ben, undated, true, "")
		for _, e := range entries {
			if e.PublishedAt == nil {
				t.Errorf("%q still undated", e.Title)
			}
		}

		// OPML has no place for sites.
		var opml strings.Builder
		if err := feed.WriteOPML(ctx, sc, &opml); err != nil || strings.Contains(opml.String(), "Engineering") {
			t.Errorf("opml = %v\n%s", err, opml.String())
		}
	})
}

func TestSiteFromSitemap(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		svc := newService(t, &clock{now: time.Now()})
		day := func(n int) string { return time.Now().AddDate(0, 0, -n).Format("2006-01-02") }
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/sitemap.xml":
				w.Header().Set("Content-Type", "application/xml")
				_, _ = io.WriteString(w, `<?xml version="1.0"?><sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
<sitemap><loc>`+srv.URL+`/page-sitemap.xml</loc></sitemap><sitemap><loc>`+srv.URL+`/post-sitemap.xml</loc></sitemap></sitemapindex>`)
			case "/post-sitemap.xml":
				w.Header().Set("Content-Type", "application/xml")
				_, _ = io.WriteString(w, `<?xml version="1.0"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
<url><loc>`+srv.URL+`/blog/a</loc><lastmod>`+day(3)+`</lastmod></url>
<url><loc>`+srv.URL+`/blog/b</loc><lastmod>`+day(1)+`</lastmod></url>
<url><loc>`+srv.URL+`/blog/c</loc><lastmod>`+day(2)+`</lastmod></url>
<url><loc>`+srv.URL+`/about</loc><lastmod>`+day(1)+`</lastmod></url>
<url><loc>https://elsewhere.example/blog/d</loc><lastmod>`+day(1)+`</lastmod></url></urlset>`)
			default:
				w.Header().Set("Content-Type", "text/html")
				_, _ = io.WriteString(w, `<html><head><link rel="alternate" type="application/rss+xml" href="/everything.xml"></head><body>A blog</body></html>`)
			}
		}))
		t.Cleanup(srv.Close)

		pv, err := svc.Preview(ctx, srv.URL+"/blog/", "", feed.Rule{})
		if err != nil {
			t.Fatal(err)
		}
		if pv.Found != feed.StepSitemap || pv.List != srv.URL+"/post-sitemap.xml" || pv.Feed != srv.URL+"/everything.xml" {
			t.Fatalf("preview = %+v", pv)
		}
		var urls []string
		for _, e := range pv.Entries {
			urls = append(urls, strings.TrimPrefix(e.URL, srv.URL))
		}
		if got := strings.Join(urls, " "); got != "/blog/b /blog/c /blog/a" {
			t.Errorf("sitemap entries = %s", got)
		}

		// The rule reads the sitemap again on each check.
		sc := db.ScopeFor(storetest.NewUser(t, db, "anna"))
		id, err := svc.AddSite(ctx, sc, feed.Site{URL: pv.URL, List: pv.List, Rule: pv.Rule})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.Refresh(ctx, sc, id); err != nil {
			t.Fatal(err)
		}
		if f, _ := feed.Get(ctx, sc, id); f.FetchError != "" || f.URL != srv.URL+"/post-sitemap.xml" || f.SiteURL != srv.URL+"/blog/" {
			t.Errorf("site = %+v", f)
		}
	})
}

// A list that writes dates as text, beside a tag that is not one, gets a
// date selector for the element holding them.
func TestSiteTextDates(t *testing.T) {
	svc := newService(t, &clock{now: time.Now()})
	card := func(slug, title, date string) string {
		return `<a class="card" href="/blog/` + slug + `"><div class="card__tags"><span>Technology</span></div>
<div class="card__meta"><span class="card__date">` + date + `</span><span>10:30 AM</span></div><h3>` + title + `</h3></a>`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/blog" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<html><body><main>`+
			card("b", "Network isolation for every service", "3 March 2026")+
			card("a", "How we moved off the monolith", "21 September 2025")+
			card("c", "Running migrations across many services", "14 July 2026")+`</main></body></html>`)
	}))
	t.Cleanup(srv.Close)

	pv, err := svc.Preview(t.Context(), srv.URL+"/blog", "", feed.Rule{})
	if err != nil {
		t.Fatal(err)
	}
	if pv.Found != feed.StepList || pv.Rule.Date != "span.card__date" {
		t.Fatalf("preview = %+v", pv)
	}
	if got := entryTitles(pv.Entries); got != "Running migrations across many services, Network isolation for every service, How we moved off the monolith" {
		t.Errorf("entries = %s", got)
	}
	if d := pv.Entries[2].Published; d == nil || d.Format("2006-01-02") != "2025-09-21" {
		t.Errorf("date = %v", d)
	}
}

func entryTitles(entries []article.Entry) string {
	var out []string
	for _, e := range entries {
		out = append(out, e.Title)
	}
	return strings.Join(out, ", ")
}
