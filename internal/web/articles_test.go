package web

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/raphi011/lectern/internal/auth"
	"github.com/raphi011/lectern/internal/config"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/store/storetest"
)

// png is a 1×1 PNG.
var png = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\x0f\x00\x00\x01\x01\x00\x05\x18\xd8N\x00\x00\x00\x00IEND\xaeB`\x82")

func testSite(t *testing.T) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chart.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
		case "/gone":
			http.NotFound(w, r)
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<html><head><title>Slow bread</title></head><body><article><h1>Slow bread</h1>
<p>Bread that rises overnight in the fridge tastes better and fits around a working day: mix in the evening, shape in the morning, bake before breakfast.</p>
<p>The cold slows the yeast but not the enzymes, so the flour has time to break down into sugars that brown in the oven and taste of something.</p>
<img src="/chart.png" alt="Rise over time"></article></body></html>`)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

var articlePath = regexp.MustCompile(`^/articles/[0-9a-f-]{36}$`)

func TestSaveAndRead(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		b := newApp(t, db, config.Config{})
		b.setup()
		site := testSite(t)

		if status, _, body := b.post("/articles", url.Values{"url": {"bread"}}); status != http.StatusUnprocessableEntity || !strings.Contains(body, "Enter a full link") {
			t.Fatalf("invalid link = %d\n%s", status, body)
		}
		status, loc, _ := b.post("/articles", url.Values{"url": {site.URL + "/bread"}})
		if status != http.StatusSeeOther || !articlePath.MatchString(loc) {
			t.Fatalf("save = %d %q", status, loc)
		}
		status, _, body := b.open(loc)
		page := b.last.Request.URL.Path
		if !regexp.MustCompile(`^/articles/slow-bread-[0-9a-f]{12}$`).MatchString(page) || !strings.HasSuffix(loc, page[len(page)-12:]) {
			t.Errorf("reader address = %q for %q", page, loc)
		}
		// Only the id at the end counts, so an old title still leads there.
		if status, to, _ := b.get("/articles/old-title-" + page[len(page)-12:]); status != http.StatusSeeOther || to != page {
			t.Errorf("stale slug = %d %q, want a redirect to %q", status, to, page)
		}
		if status != http.StatusOK || !strings.Contains(body, "Slow bread") || !strings.Contains(body, "rises overnight") {
			t.Fatalf("reader = %d\n%s", status, body)
		}
		img := regexp.MustCompile(`src="(/img/[0-9a-f]{64}\.png)"`).FindStringSubmatch(body)
		if img == nil {
			t.Fatalf("reader shows no stored image:\n%s", body)
		}
		if status, _, raw := b.get(img[1]); status != http.StatusOK || raw != string(png) ||
			b.last.Header.Get("Content-Type") != "image/png" || !strings.Contains(b.last.Header.Get("Cache-Control"), "immutable") {
			t.Errorf("image = %d %q", status, b.last.Header)
		}
		if status, _, _ := b.get("/img/" + strings.Repeat("0", 64) + ".png"); status != http.StatusNotFound {
			t.Errorf("unknown image = %d", status)
		}

		if status, _, body := b.get("/library"); status != http.StatusOK || !strings.Contains(body, `href="`+page+`"`) || !strings.Contains(body, "1 unread") {
			t.Fatalf("library = %d\n%s", status, body)
		}

		// Before a search, the search page lists what was opened last.
		if _, _, body := b.get("/search"); !strings.Contains(body, "Recently opened") || !strings.Contains(body, `href="`+page+`"`) {
			t.Errorf("search page lacks the opened article:\n%s", body)
		}

		// The reader opens again where the user stopped.
		for _, bad := range []string{"", "x", "-1", "10001"} {
			if status, _, _ := b.post(loc+"/position", url.Values{"position": {bad}}); status != http.StatusBadRequest {
				t.Errorf("position %q = %d", bad, status)
			}
		}
		if status, _, _ := b.post(loc+"/position", url.Values{"position": {"4200"}}); status != http.StatusNoContent {
			t.Fatalf("position = %d", status)
		}
		if _, _, body := b.open(loc); !strings.Contains(body, `data-position="4200"`) {
			t.Errorf("reader misses the saved position:\n%s", body)
		}

		// Star, then archive from the reader: back to the library, where
		// the article is no longer unread but is starred and archived.
		if status, back, _ := b.post(loc+"/star", url.Values{"on": {"1"}, "next": {loc}}); status != http.StatusSeeOther || back != loc {
			t.Fatalf("star = %d %q", status, back)
		}
		if status, back, _ := b.post(loc+"/archive", url.Values{"on": {"1"}, "next": {"https://evil.example.com/"}}); status != http.StatusSeeOther || back != "/" {
			t.Fatalf("archive with a foreign next = %d %q", status, back)
		}
		if _, _, body := b.get("/library"); strings.Contains(body, loc) || strings.Contains(body, "unread</span>") {
			t.Error("archived article still unread")
		}
		for _, view := range []string{"starred", "archive"} {
			if _, _, body := b.get("/library?view=" + view); !strings.Contains(body, loc) {
				t.Errorf("%s view misses the article", view)
			}
		}

		// A failed fetch shows why, with a retry button.
		_, gone, _ := b.post("/articles", url.Values{"url": {site.URL + "/gone"}})
		if _, _, body := b.open(gone); !strings.Contains(body, "answered with an error") || !strings.Contains(body, `action="`+gone+`/refetch"`) {
			t.Errorf("failed article page:\n%s", body)
		}
		if status, back, _ := b.post(gone+"/refetch", nil); status != http.StatusSeeOther || back != gone {
			t.Errorf("refetch = %d %q", status, back)
		}

		if status, _, _ := b.get("/articles/not-an-id"); status != http.StatusNotFound {
			t.Errorf("bad id = %d", status)
		}

		// Another user cannot read or change it.
		other := newUserBrowser(t, b, db, "ben")
		if status, _, _ := other.get(loc); status != http.StatusNotFound {
			t.Errorf("other user's reader = %d", status)
		}
		if status, _, _ := other.post(loc+"/star", url.Values{"on": {"0"}}); status != http.StatusNotFound {
			t.Errorf("other user's star = %d", status)
		}
		if status, _, _ := other.post(loc+"/position", url.Values{"position": {"10"}}); status != http.StatusNotFound {
			t.Errorf("other user's position = %d", status)
		}
		if status, _, _ := other.get(img[1]); status != http.StatusNotFound {
			t.Errorf("other user's image = %d", status)
		}

		// German smoke test (T9).
		if status, _, body := b.get("/library?view=starred", "Accept-Language", "de"); status != http.StatusOK || !strings.Contains(body, "Markiert") {
			t.Errorf("German library = %d", status)
		}
	})
}

// newUserBrowser adds a member with testPassword and returns a browser on
// b's app signed in as them.
func newUserBrowser(t *testing.T, b *browser, db *store.DB, name string) *browser {
	t.Helper()
	hash, err := auth.HashPassword(testPassword)
	if err != nil {
		t.Fatal(err)
	}
	err = db.System().Tx(t.Context(), func(ctx context.Context, q store.Querier) error {
		now := store.Now()
		_, err := q.Exec(ctx, `INSERT INTO users (id, username, username_key, name, password_hash, role, theme, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 'member', 'system', ?, ?)`, store.NewID(), name, name, name, hash, now, now)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	o := &browser{t: t, base: b.base, c: &http.Client{CheckRedirect: b.c.CheckRedirect}}
	o.c.Jar, _ = newJar()
	if status, _, body := o.post("/signin", url.Values{"username": {name}, "password": {testPassword}}); status != http.StatusSeeOther {
		t.Fatalf("%s sign-in = %d\n%s", name, status, body)
	}
	return o
}

func newJar() (http.CookieJar, error) { return cookiejar.New(nil) }

func TestReadingPreferences(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		b := newApp(t, db, config.Config{})
		b.setup()
		_, loc, _ := b.post("/articles", url.Values{"url": {testSite(t).URL + "/bread"}})
		other := newUserBrowser(t, b, db, "ben")
		checkSettings := func(user *browser, font, size, width string) {
			t.Helper()
			_, _, body := user.get("/account")
			if !strings.Contains(body, `name="article_font" value="`+font+`" checked`) {
				t.Fatalf("missing font %q", font)
			}
			for name, value := range map[string]string{"article_size": size, "article_width": width} {
				_, after, _ := strings.Cut(body, `name="`+name+`"`)
				options, _, _ := strings.Cut(after, "</select>")
				if !strings.Contains(options, `value="`+value+`" selected`) {
					t.Fatalf("%s missing selection %q", name, value)
				}
			}
		}
		check := func(font, size, width string) {
			t.Helper()
			attrs := `class="reader" data-font="` + font + `" data-size="` + size + `" data-width="` + width + `"`
			if status, _, body := b.open(loc); status != http.StatusOK || !strings.Contains(body, attrs) {
				t.Fatalf("reader missing %q, status %d", attrs, status)
			}
			checkSettings(b, font, size, width)
		}
		check("literata", "standard", "standard")
		for _, pref := range []struct{ font, size, width string }{
			{"newsreader", "small", "narrow"}, {"source-serif-4", "largest", "standard"}, {"literata", "standard", "wide"}, {"source-sans-3", "large", "wide"},
		} {
			form := url.Values{"article_font": {pref.font}, "article_size": {pref.size}, "article_width": {pref.width}}
			if status, _, _ := b.post("/account/reading", form); status != http.StatusSeeOther {
				t.Fatalf("save %v = %d", pref, status)
			}
			check(pref.font, pref.size, pref.width)
		}
		checkSettings(other, "literata", "standard", "standard")
		for _, field := range []string{"article_font", "article_size", "article_width"} {
			form := url.Values{"article_font": {"literata"}, "article_size": {"small"}, "article_width": {"narrow"}}
			form.Set(field, "unknown")
			if status, _, _ := b.post("/account/reading", form); status != http.StatusUnprocessableEntity {
				t.Fatalf("invalid %s = %d", field, status)
			}
			check("source-sans-3", "large", "wide")
		}
	})
}
