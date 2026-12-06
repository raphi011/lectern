package web

import (
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/raphi011/lectern/internal/auth"
	"github.com/raphi011/lectern/internal/config"
	"github.com/raphi011/lectern/internal/epub"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/store/storetest"
)

var tokenPattern = regexp.MustCompile(`<code class="token">([A-Za-z0-9_-]{43})</code>`)

// createToken makes an API token on the account page and returns it.
func (b *browser) createToken(name string) string {
	b.t.Helper()
	status, _, body := b.post("/account/tokens", url.Values{"name": {name}})
	m := tokenPattern.FindStringSubmatch(body)
	if status != http.StatusOK || m == nil {
		b.t.Fatalf("create token = %d\n%s", status, body)
	}
	return m[1]
}

// opds requests an OPDS path with token as the Basic password; "" sends no
// credentials. It uses no cookies.
func (b *browser) opds(path, token string) (int, string) {
	b.t.Helper()
	req, _ := http.NewRequestWithContext(b.t.Context(), http.MethodGet, b.base+path, nil)
	if token != "" {
		req.SetBasicAuth("whoever", token)
	}
	res, err := (&http.Client{CheckRedirect: b.c.CheckRedirect}).Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var sb strings.Builder
	_, _ = io.Copy(&sb, res.Body)
	b.last = res
	return res.StatusCode, sb.String()
}

func TestOPDS(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		b := newApp(t, db, config.Config{})
		b.setup()
		site := testSite(t)
		_, loc, _ := b.post("/articles", url.Values{"url": {site.URL + "/bread"}})
		id := strings.TrimPrefix(loc, "/articles/")
		b.post("/articles", url.Values{"url": {site.URL + "/gone"}}) // failed: no book

		if status, _, body := b.post("/account/tokens", url.Values{"name": {" "}}); status != http.StatusUnprocessableEntity || !strings.Contains(body, "Fill this in") {
			t.Fatalf("token without name = %d\n%s", status, body)
		}
		token := b.createToken("Kobo")
		if _, _, body := b.get("/account"); strings.Contains(body, token) || !strings.Contains(body, "Kobo") ||
			!strings.Contains(body, "Never used") || !strings.Contains(body, b.base+"/opds") {
			t.Errorf("account page after creating:\n%s", body)
		}

		if status, _ := b.opds("/opds", ""); status != http.StatusUnauthorized || !strings.HasPrefix(b.last.Header.Get("WWW-Authenticate"), "Basic") {
			t.Errorf("no credentials = %d %q", status, b.last.Header.Get("WWW-Authenticate"))
		}
		if status, _ := b.opds("/opds", "wrong"); status != http.StatusUnauthorized {
			t.Errorf("wrong token = %d", status)
		}
		// A token opens the catalog only, not the app.
		if status, _ := b.opds("/library", token); status != http.StatusFound {
			t.Errorf("token on /library = %d, want a redirect to sign in", status)
		}

		status, body := b.opds("/opds", token)
		if status != http.StatusOK || !strings.Contains(b.last.Header.Get("Content-Type"), "kind=navigation") ||
			!strings.Contains(body, `href="/opds/unread"`) || !strings.Contains(body, `href="/opds/tags"`) {
			t.Fatalf("root = %d\n%s", status, body)
		}
		wellFormed(t, body)

		status, body = b.opds("/opds/unread", token)
		if status != http.StatusOK || !strings.Contains(b.last.Header.Get("Content-Type"), "kind=acquisition") ||
			!strings.Contains(body, "<title>Slow bread</title>") || strings.Count(body, "<entry>") != 1 ||
			!strings.Contains(body, `href="/opds/articles/`+id+`/epub"`) {
			t.Fatalf("unread = %d\n%s", status, body)
		}
		wellFormed(t, body)

		status, book := b.opds("/opds/articles/"+id+"/epub", token)
		if status != http.StatusOK || b.last.Header.Get("Content-Type") != epub.MediaType ||
			!strings.HasPrefix(book, "PK") || !strings.Contains(b.last.Header.Get("Content-Disposition"), "Slow bread.epub") {
			t.Fatalf("book = %d %q", status, b.last.Header)
		}
		if _, _, body := b.get("/account"); !strings.Contains(body, "Last used Today") {
			t.Errorf("account page after use lacks the last use:\n%s", body)
		}

		// Another user's token sees none of it.
		other := newUserBrowser(t, b, db, "ben").createToken("Ben's")
		if _, body := b.opds("/opds/unread", other); strings.Contains(body, "Slow bread") {
			t.Error("another user's catalog lists the article")
		}
		if status, _ := b.opds("/opds/articles/"+id+"/epub", other); status != http.StatusNotFound {
			t.Errorf("another user's book = %d", status)
		}

		if cc := b.last.Header.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("book Cache-Control = %q, want no-store", cc)
		}

		// Tokens end when their owner hasn't signed in for MaxSessionAge,
		// as sessions do, and work again after a sign-in.
		b.wait(auth.MaxSessionAge)
		if status, _ := b.opds("/opds", token); status != http.StatusUnauthorized {
			t.Errorf("token %v after the last sign-in = %d", auth.MaxSessionAge, status)
		}
		if status, _, body := b.post("/signin", url.Values{"username": {"anna"}, "password": {testPassword}}); status != http.StatusSeeOther {
			t.Fatalf("sign-in = %d\n%s", status, body)
		}
		if status, _ := b.opds("/opds", token); status != http.StatusOK {
			t.Errorf("token after signing in again = %d", status)
		}

		// Nobody revokes another user's token; revoked tokens stop working.
		tokenID := regexp.MustCompile(`/account/tokens/([0-9a-f-]{36})/revoke`).FindStringSubmatch(func() string { _, _, s := b.get("/account"); return s }())
		ben := newUserBrowser(t, b, db, "cleo")
		if status, _, _ := ben.post("/account/tokens/"+tokenID[1]+"/revoke", nil); status != http.StatusNotFound {
			t.Errorf("revoking another user's token = %d", status)
		}
		if status, _ := b.opds("/opds", token); status != http.StatusOK {
			t.Errorf("token after another user tried to revoke it = %d", status)
		}
		if status, loc, _ := b.post("/account/tokens/"+tokenID[1]+"/revoke", nil); status != http.StatusSeeOther || loc != "/account" {
			t.Fatalf("revoke = %d %q", status, loc)
		}
		if status, _ := b.opds("/opds", token); status != http.StatusUnauthorized {
			t.Errorf("revoked token = %d", status)
		}
	})
}

func TestEPUBDownloads(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		b := newApp(t, db, config.Config{})
		b.setup()
		site := testSite(t)
		_, loc, _ := b.post("/articles", url.Values{"url": {site.URL + "/bread"}})
		_, failed, _ := b.post("/articles", url.Values{"url": {site.URL + "/gone"}})

		if _, _, body := b.open(loc); !strings.Contains(body, `href="`+loc+`/epub"`) {
			t.Errorf("reader has no EPUB link:\n%s", body)
		}
		if _, _, body := b.get("/library"); !strings.Contains(body, `href="/library/unread.epub"`) {
			t.Errorf("library has no EPUB link:\n%s", body)
		}
		if status, _, book := b.get(loc + "/epub"); status != http.StatusOK || !strings.HasPrefix(book, "PK") {
			t.Errorf("article book = %d", status)
		}
		if status, _, _ := b.get(failed + "/epub"); status != http.StatusNotFound {
			t.Errorf("book of an article without text = %d", status)
		}
		status, _, book := b.get("/library/unread.epub")
		if status != http.StatusOK || b.last.Header.Get("Content-Type") != epub.MediaType || !strings.HasPrefix(book, "PK") ||
			!strings.Contains(b.last.Header.Get("Content-Disposition"), "Unread") {
			t.Errorf("unread book = %d %q", status, b.last.Header)
		}
		// Signed out, the browser routes send to sign-in.
		o := &browser{t: t, base: b.base, c: &http.Client{CheckRedirect: b.c.CheckRedirect}}
		if status, _, _ := o.get("/library/unread.epub"); status != http.StatusFound {
			t.Errorf("signed out = %d", status)
		}
	})
}

// Feeds carry their length, also past Go's write buffer, where it would
// otherwise send them chunked.
func TestFeedContentLength(t *testing.T) {
	f := atomFeed{Title: "Unread"}
	for range 100 {
		f.Entries = append(f.Entries, atomEntry{Title: strings.Repeat("words ", 20)})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		new(Server).writeFeed(w, r, acquisitionType, f)
	}))
	defer srv.Close()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, _ := io.ReadAll(res.Body)
	if len(res.TransferEncoding) > 0 || res.ContentLength != int64(len(body)) || len(body) < 10_000 {
		t.Errorf("transfer encoding %q, Content-Length %d, body %d bytes", res.TransferEncoding, res.ContentLength, len(body))
	}
}

func wellFormed(t *testing.T, doc string) {
	t.Helper()
	if err := xml.Unmarshal([]byte(doc), new(struct{})); err != nil {
		t.Errorf("not well formed: %v\n%s", err, doc)
	}
}
