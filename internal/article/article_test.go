package article_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/fetch"
	"github.com/raphi011/lectern/internal/form"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/store/storetest"
)

// png is a 1×1 PNG.
var png = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\x0f\x00\x00\x01\x01\x00\x05\x18\xd8N\x00\x00\x00\x00IEND\xaeB`\x82")

const post = `<html><head><title>On tests</title></head><body><article><h1>On tests</h1>
<p>A test that never fails tells you nothing, and a test that fails at random tells you less than nothing, because it teaches everyone to ignore red builds.</p>
<p>Write the test that fails for the reason you care about, watch it fail, and only then make it pass. It takes a minute and saves an afternoon.</p>
<img src="/pic.png" alt="A chart"><img src="/missing.png" alt="Gone">
</article></body></html>`

// site serves a post at any path but /gone (404) and counts page requests.
type site struct {
	*httptest.Server
	pages atomic.Int32
	down  atomic.Bool
}

func newSite(t *testing.T) *site {
	t.Helper()
	s := &site{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/pic.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
		case r.URL.Path == "/missing.png":
			http.NotFound(w, r)
		case r.URL.Path == "/shell":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<html><head><title>App</title></head><body><div id="app"></div><script src="/app.js"></script></body></html>`)
		case s.down.Load():
			http.Error(w, "down", http.StatusServiceUnavailable)
		default:
			s.pages.Add(1)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, post)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func newService(t *testing.T) (*article.Service, string) {
	t.Helper()
	dir := t.TempDir()
	f := fetch.New().AllowForTest(func(ap netip.AddrPort) bool { return ap.Addr().IsLoopback() }, 0)
	return article.New(f, nil, dir, slog.New(slog.DiscardHandler), time.Now), dir
}

func TestSave(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		svc, dir := newService(t)
		web := newSite(t)
		user := storetest.NewUser(t, db, "anna")
		sc := db.ScopeFor(user)

		for _, bad := range []string{"", "not a link", "ftp://example.com/x", "http://" + strings.Repeat("a", 2100) + ".com/"} {
			var fe form.FieldErrors
			if _, err := svc.Save(ctx, sc, bad); !errors.As(err, &fe) || fe["url"] == "" {
				t.Errorf("Save(%.30q) = %v, want a url field error", bad, err)
			}
		}

		id, err := svc.Save(ctx, sc, web.URL+"/post?utm_source=x")
		if err != nil {
			t.Fatal(err)
		}
		a, err := article.Get(ctx, sc, id)
		if err != nil {
			t.Fatal(err)
		}
		if a.FetchStatus != article.Done || a.Title != "On tests" || a.WordCount < 40 || a.SavedAt == nil {
			t.Fatalf("saved article = %+v", a)
		}
		// The image that loaded is stored and referenced; the missing one is dropped.
		var name string
		if i := strings.Index(a.Markdown, article.ImagePath); i < 0 || strings.Contains(a.Markdown, "missing") {
			t.Fatalf("markdown images:\n%s", a.Markdown)
		} else {
			name = strings.TrimSuffix(strings.SplitN(a.Markdown[i+len(article.ImagePath):], ")", 2)[0], ")")
		}
		f, ctype, err := svc.OpenImage(sc, name)
		if err != nil || ctype != "image/png" {
			t.Fatalf("OpenImage(%q) = %q, %v", name, ctype, err)
		}
		_ = f.Close()
		if _, err := os.Stat(filepath.Join(dir, user.String(), "html", id.String()+".html.gz")); err != nil {
			t.Errorf("fetched page not stored: %v", err)
		}

		// The same link, spelled differently, is the same article and is
		// not fetched again; saving it again brings it back from the archive.
		if err := article.SetArchived(ctx, sc, id, true, time.Now()); err != nil {
			t.Fatal(err)
		}
		again, err := svc.Save(ctx, sc, strings.Replace(web.URL, "http://", "HTTP://", 1)+"/post#top")
		if err != nil || again != id {
			t.Fatalf("second save = %v, %v; want %v", again, err, id)
		}
		if n := web.pages.Load(); n != 1 {
			t.Errorf("page fetched %d times, want 1", n)
		}
		if a, _ := article.Get(ctx, sc, id); a.ArchivedAt != nil {
			t.Error("saving again left the article archived")
		}
	})
}

func TestSavePage(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		svc, _ := newService(t)
		web := newSite(t)
		sc := db.ScopeFor(storetest.NewUser(t, db, "anna"))

		for _, bad := range [][]byte{nil, []byte("  \n"), make([]byte, fetch.MaxPageBytes+1)} {
			var fe form.FieldErrors
			if _, err := svc.SavePage(ctx, sc, web.URL+"/post", bad); !errors.As(err, &fe) || fe["html"] == "" {
				t.Errorf("SavePage(%d bytes) = %v, want an html field error", len(bad), err)
			}
		}

		// The site refuses lectern, but the page came from the browser;
		// its images are still fetched.
		web.down.Store(true)
		id, err := svc.SavePage(ctx, sc, web.URL+"/post", []byte(post))
		if err != nil {
			t.Fatal(err)
		}
		a, _ := article.Get(ctx, sc, id)
		if a.FetchStatus != article.Done || a.Title != "On tests" || !strings.Contains(a.Markdown, article.ImagePath) {
			t.Fatalf("saved page = %+v", a)
		}
		if n := web.pages.Load(); n != 0 {
			t.Errorf("page fetched %d times, want 0", n)
		}

		// Sending the page again replaces what a failed fetch left.
		web.down.Store(true)
		id2, _ := svc.Save(ctx, sc, web.URL+"/later")
		if again, err := svc.SavePage(ctx, sc, web.URL+"/later", []byte(post)); err != nil || again != id2 {
			t.Fatalf("SavePage after failed fetch = %v, %v; want %v", again, err, id2)
		}
		if a, _ := article.Get(ctx, sc, id2); a.FetchStatus != article.Done {
			t.Errorf("after sending the page: %s", a.FetchStatus)
		}
	})
}

// renderer is a Renderer that returns post as the page at any URL.
type renderer struct{ calls atomic.Int32 }

func (r *renderer) Render(_ context.Context, rawURL string) (fetch.Result, error) {
	r.calls.Add(1)
	u, err := url.Parse(rawURL)
	return fetch.Result{URL: u, ContentType: "text/html", Body: []byte(post)}, err
}

func TestRenderFallback(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		web := newSite(t)
		sc := db.ScopeFor(storetest.NewUser(t, db, "anna"))
		f := fetch.New().AllowForTest(func(ap netip.AddrPort) bool { return ap.Addr().IsLoopback() }, 0)

		// Without a renderer, a page built by scripts has nothing to read.
		id, err := article.New(f, nil, t.TempDir(), slog.New(slog.DiscardHandler), time.Now).Save(ctx, sc, web.URL+"/shell")
		if err != nil {
			t.Fatal(err)
		}
		if a, _ := article.Get(ctx, sc, id); a.FetchStatus != article.Failed || a.FetchError != article.ErrNoArticle {
			t.Fatalf("without renderer: %s %q", a.FetchStatus, a.FetchError)
		}

		r := &renderer{}
		svc := article.New(f, r, t.TempDir(), slog.New(slog.DiscardHandler), time.Now)
		if err := svc.Refetch(ctx, sc, id); err != nil {
			t.Fatal(err)
		}
		if a, _ := article.Get(ctx, sc, id); a.FetchStatus != article.Done || a.Title != "On tests" {
			t.Fatalf("with renderer: %s %q", a.FetchStatus, a.Title)
		}
		// A page plain fetching can read never reaches the renderer.
		if _, err := svc.Save(ctx, sc, web.URL+"/post"); err != nil {
			t.Fatal(err)
		}
		if n := r.calls.Load(); n != 1 {
			t.Errorf("renderer called %d times, want 1", n)
		}
	})
}

func TestFetchFailure(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		svc, _ := newService(t)
		web := newSite(t)
		sc := db.ScopeFor(storetest.NewUser(t, db, "anna"))

		web.down.Store(true)
		id, err := svc.Save(ctx, sc, web.URL+"/post")
		if err != nil {
			t.Fatal(err)
		}
		if a, _ := article.Get(ctx, sc, id); a.FetchStatus != article.Failed || a.FetchError != article.ErrHTTPStatus {
			t.Fatalf("after a 503: %s %q", a.FetchStatus, a.FetchError)
		}
		web.down.Store(false)
		if err := svc.Refetch(ctx, sc, id); err != nil {
			t.Fatal(err)
		}
		if a, _ := article.Get(ctx, sc, id); a.FetchStatus != article.Done || a.FetchError != "" {
			t.Fatalf("after refetch: %s %q", a.FetchStatus, a.FetchError)
		}

		// A failed article is fetched again when saved again.
		web.down.Store(true)
		id2, _ := svc.Save(ctx, sc, web.URL+"/other")
		web.down.Store(false)
		if _, err := svc.Save(ctx, sc, web.URL+"/other"); err != nil {
			t.Fatal(err)
		}
		if a, _ := article.Get(ctx, sc, id2); a.FetchStatus != article.Done {
			t.Errorf("saved again after failing: %s", a.FetchStatus)
		}
	})
}

func TestListViewsAndPaging(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		svc, _ := newService(t)
		web := newSite(t)
		sc := db.ScopeFor(storetest.NewUser(t, db, "anna"))

		var ids []string
		for i := range article.PageSize + 3 {
			id, err := svc.Save(ctx, sc, fmt.Sprintf("%s/p/%d", web.URL, i))
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id.String())
		}
		first, next, err := article.List(ctx, sc, article.Unread, "", "")
		if err != nil || len(first) != article.PageSize || next == "" {
			t.Fatalf("first page: %d, %q, %v", len(first), next, err)
		}
		if first[0].ID.String() != ids[len(ids)-1] {
			t.Error("newest article is not first")
		}
		rest, next, err := article.List(ctx, sc, article.Unread, "", next)
		if err != nil || len(rest) != 3 || next != "" {
			t.Fatalf("second page: %d, %q, %v", len(rest), next, err)
		}
		if rest[2].ID.String() != ids[0] {
			t.Error("oldest article is not last")
		}
		small, next, err := article.ListN(ctx, sc, article.Unread, "", "", 2)
		if err != nil || len(small) != 2 || next == "" {
			t.Fatalf("page of 2: %d, %q, %v", len(small), next, err)
		}
		if after, _, _ := article.ListN(ctx, sc, article.Unread, "", next, 2); len(after) != 2 || after[0].ID != first[2].ID {
			t.Error("page of 2 does not continue at the third article")
		}

		a := first[0].ID
		if err := article.SetStarred(ctx, sc, a, true, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := article.SetArchived(ctx, sc, a, true, time.Now()); err != nil {
			t.Fatal(err)
		}
		for v, want := range map[article.View]int{article.Starred: 1, article.Archived: 1} {
			got, _, err := article.List(ctx, sc, v, "", "")
			if err != nil || len(got) != want || got[0].ID != a {
				t.Errorf("%s: %d articles, %v", v, len(got), err)
			}
		}
		if got, _, _ := article.List(ctx, sc, article.Unread, "", ""); got[0].ID == a {
			t.Error("archived article still unread")
		}
		if n, err := article.CountUnread(ctx, sc); err != nil || n != article.PageSize+2 {
			t.Errorf("CountUnread = %d, %v; want %d", n, err, article.PageSize+2)
		}
		other := db.ScopeFor(storetest.NewUser(t, db, "ben"))
		if n, err := article.CountUnread(ctx, other); err != nil || n != 0 {
			t.Errorf("ben's CountUnread = %d, %v", n, err)
		}
	})
}

// T8: one user can neither see nor change another user's articles and
// images, even knowing their ids.
func TestIsolation(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		svc, _ := newService(t)
		web := newSite(t)
		anna := db.ScopeFor(storetest.NewUser(t, db, "anna"))
		ben := db.ScopeFor(storetest.NewUser(t, db, "ben"))

		id, err := svc.Save(ctx, anna, web.URL+"/post")
		if err != nil {
			t.Fatal(err)
		}
		a, _ := article.Get(ctx, anna, id)
		i := strings.Index(a.Markdown, article.ImagePath)
		name := strings.SplitN(a.Markdown[i+len(article.ImagePath):], ")", 2)[0]

		if _, err := article.Get(ctx, ben, id); !errors.Is(err, article.ErrNotFound) {
			t.Errorf("ben Get = %v, want ErrNotFound", err)
		}
		if err := article.SetArchived(ctx, ben, id, true, time.Now()); !errors.Is(err, article.ErrNotFound) {
			t.Errorf("ben SetArchived = %v", err)
		}
		if err := article.SetStarred(ctx, ben, id, true, time.Now()); !errors.Is(err, article.ErrNotFound) {
			t.Errorf("ben SetStarred = %v", err)
		}
		if err := svc.Refetch(ctx, ben, id); !errors.Is(err, article.ErrNotFound) {
			t.Errorf("ben Refetch = %v", err)
		}
		if got, _, _ := article.List(ctx, ben, article.Unread, "", ""); len(got) != 0 {
			t.Errorf("ben lists %d articles", len(got))
		}
		if _, _, err := svc.OpenImage(ben, name); !errors.Is(err, article.ErrNoImage) {
			t.Errorf("ben OpenImage = %v", err)
		}
		// Ben saving the same link gets his own row.
		benID, err := svc.Save(ctx, ben, web.URL+"/post")
		if err != nil || benID == id {
			t.Errorf("ben's save = %v, %v", benID, err)
		}
		if a, _ := article.Get(ctx, anna, id); a.StarredAt != nil || a.ArchivedAt != nil {
			t.Error("anna's article changed")
		}
	})
}

func TestURLKey(t *testing.T) {
	for in, want := range map[string]string{
		"HTTPS://Example.COM":                    "https://example.com/",
		"https://example.com:443/a#frag":         "https://example.com/a",
		"http://example.com:80/a?utm_source=x&b": "http://example.com/a?b=",
		"http://example.com:8080/a?z=1&a=2":      "http://example.com:8080/a?a=2&z=1",
		"https://[2001:db8::1]:443/":             "https://[2001:db8::1]/",
	} {
		if got := article.URLKey(in); got != want {
			t.Errorf("Key(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReextract(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		svc, dir := newService(t)
		web := newSite(t)
		user := storetest.NewUser(t, db, "anna")
		sc := db.ScopeFor(user)
		id, err := svc.Save(ctx, sc, web.URL+"/post")
		if err != nil {
			t.Fatal(err)
		}
		before, _ := article.Get(ctx, sc, id)
		if before.FetchedURL != web.URL+"/post" {
			t.Errorf("FetchedURL = %q", before.FetchedURL)
		}

		// From the stored page: the site is not asked for it again.
		if err := svc.Reextract(ctx, sc, id); err != nil {
			t.Fatal(err)
		}
		if a, _ := article.Get(ctx, sc, id); a.Markdown != before.Markdown || web.pages.Load() != 1 {
			t.Errorf("after reextract: %d page fetches, markdown:\n%s", web.pages.Load(), a.Markdown)
		}

		// With its image gone from the web, the article keeps what it has.
		web.Close()
		if err := svc.Reextract(ctx, sc, id); !errors.Is(err, article.ErrImagesLost) {
			t.Errorf("Reextract without images = %v, want ErrImagesLost", err)
		}
		if a, _ := article.Get(ctx, sc, id); a.Markdown != before.Markdown {
			t.Errorf("markdown changed:\n%s", a.Markdown)
		}

		if err := os.Remove(filepath.Join(dir, user.String(), "html", id.String()+".html.gz")); err != nil {
			t.Fatal(err)
		}
		if err := svc.Reextract(ctx, sc, id); !errors.Is(err, article.ErrNoPage) {
			t.Errorf("Reextract without a page = %v, want ErrNoPage", err)
		}
	})
}
