package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/raphi011/lectern/internal/auth"
	"github.com/raphi011/lectern/internal/config"
	"github.com/raphi011/lectern/internal/fetch"
	"github.com/raphi011/lectern/internal/sso/ssotest"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/store/storetest"
)

const testPassword = "correct horse battery"

// browser is a client that keeps cookies and does not follow redirects.
type browser struct {
	t    *testing.T
	base string
	c    *http.Client
	// skew is how far the app's clock runs ahead, in nanoseconds.
	skew atomic.Int64
	// last is the latest response, its body already read.
	last *http.Response
}

func newApp(t *testing.T, db *store.DB, cfg config.Config) *browser {
	t.Helper()
	s, err := New(cfg, db, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	b := &browser{t: t, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}}
	s.clock = func() time.Time { return time.Now().Add(time.Duration(b.skew.Load())) }
	// Test sites are served from loopback, which the real fetcher refuses.
	loopback := func(ap netip.AddrPort) bool { return ap.Addr().IsLoopback() }
	s.useFetcher(fetch.New().AllowForTest(loopback, 0), nil, t.TempDir())
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	b.base = ts.URL
	return b
}

// wait moves the app's clock forward.
func (b *browser) wait(d time.Duration) { b.skew.Add(int64(d)) }

// cookie returns the named cookie the latest response set, or fails.
func (b *browser) cookie(name string) *http.Cookie {
	b.t.Helper()
	for _, c := range b.last.Cookies() {
		if c.Name == name {
			return c
		}
	}
	b.t.Fatalf("response set no %s cookie", name)
	return nil
}

func (b *browser) do(req *http.Request) (status int, location, body string) {
	b.t.Helper()
	res, err := b.c.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(res.Body)
	b.last = res
	return res.StatusCode, res.Header.Get("Location"), string(raw)
}

func (b *browser) get(path string, header ...string) (int, string, string) {
	b.t.Helper()
	if !strings.HasPrefix(path, "http") {
		path = b.base + path
	}
	req, _ := http.NewRequestWithContext(b.t.Context(), http.MethodGet, path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	return b.do(req)
}

// open is get for an article's reader page: the address a save redirects
// to names the article by id, and the reader sends that on to its readable
// address.
func (b *browser) open(path string) (int, string, string) {
	b.t.Helper()
	status, loc, body := b.get(path)
	if status == http.StatusSeeOther && strings.HasPrefix(loc, "/articles/") {
		return b.get(loc)
	}
	return status, loc, body
}

func (b *browser) post(path string, form url.Values, header ...string) (int, string, string) {
	b.t.Helper()
	req, _ := http.NewRequestWithContext(b.t.Context(), http.MethodPost, b.base+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	return b.do(req)
}

func (b *browser) setup() {
	b.t.Helper()
	status, loc, body := b.post("/setup", url.Values{
		"base_url": {b.base}, "name": {"Anna"}, "username": {"anna"}, "password": {testPassword},
	})
	if status != http.StatusSeeOther || loc != "/" {
		b.t.Fatalf("setup = %d %q\n%s", status, loc, body)
	}
}

func TestSetupSignInSignOut(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		b := newApp(t, db, config.Config{})

		if status, loc, _ := b.get("/library"); status != http.StatusFound || loc != "/setup" {
			t.Fatalf("before setup: %d %q, want a redirect to /setup", status, loc)
		}
		if status, _, body := b.get("/setup"); status != http.StatusOK || !strings.Contains(body, `name="base_url"`) {
			t.Fatalf("setup page = %d", status)
		}
		if status, _, body := b.post("/setup", url.Values{"base_url": {b.base}, "username": {"a"}}); status != http.StatusUnprocessableEntity || !strings.Contains(body, "Use 2 to 32 characters.") {
			t.Fatalf("invalid setup = %d\n%s", status, body)
		}
		b.setup()
		if status, _, body := b.get("/library"); status != http.StatusOK || !strings.Contains(body, "Nothing saved yet.") {
			t.Fatalf("library = %d\n%s", status, body)
		}
		if status, loc, _ := b.get("/setup"); status != http.StatusFound || loc != "/signin" {
			t.Errorf("setup after setup: %d %q", status, loc)
		}
		if status, _, body := b.get("/account"); status != http.StatusOK || !strings.Contains(body, "<dd>anna</dd>") || !strings.Contains(body, `action="/signout"`) {
			t.Errorf("account = %d\n%s", status, body)
		}

		// A write another site makes the browser send is refused.
		if status, _, _ := b.post("/signout", nil, "Sec-Fetch-Site", "cross-site"); status != http.StatusForbidden {
			t.Errorf("cross-site sign-out = %d, want 403", status)
		}
		if status, loc, _ := b.post("/signout", nil); status != http.StatusSeeOther || loc != "/signin" {
			t.Fatalf("sign-out = %d %q", status, loc)
		}
		if status, loc, _ := b.get("/library"); status != http.StatusFound || loc != "/signin?next=%2Flibrary" {
			t.Errorf("signed out: %d %q", status, loc)
		}

		if status, _, body := b.post("/signin", url.Values{"username": {"anna"}, "password": {"wrong password"}}); status != http.StatusUnauthorized || !strings.Contains(body, "don&#39;t match") {
			t.Errorf("wrong password = %d\n%s", status, body)
		}
		// next is only followed within the app.
		for next, want := range map[string]string{"/library": "/library", "https://evil.example.com": "/"} {
			status, loc, _ := b.post("/signin", url.Values{"username": {"anna"}, "password": {testPassword}, "next": {next}})
			if status != http.StatusSeeOther || loc != want {
				t.Errorf("sign-in with next=%q: %d %q, want %q", next, status, loc, want)
			}
		}
		if status, _, body := b.get("/nope"); status != http.StatusNotFound || !strings.Contains(body, "Page not found") {
			t.Errorf("unknown page = %d", status)
		}
	})
}

func TestSingleSignOnCreatesAccount(t *testing.T) {
	provider := ssotest.New(t)
	db := storetest.SQLite(t)
	b := newApp(t, db, config.Config{OIDC: config.OIDC{
		Issuer: provider.URL, ClientID: ssotest.ClientID, ClientSecret: ssotest.ClientSecret, Name: "Pocket ID",
	}})
	b.setup()
	b.post("/signout", nil)
	if _, _, body := b.get("/signin"); !strings.Contains(body, "Sign in with Pocket ID") {
		t.Fatalf("no SSO button:\n%s", body)
	}

	signIn := func() {
		t.Helper()
		status, authURL, body := b.post("/auth/oidc/start", url.Values{"next": {"/library"}})
		if status != http.StatusSeeOther {
			t.Fatalf("start = %d\n%s", status, body)
		}
		callback := provider.Authorize(authURL, ssotest.Claims{Subject: "sub-1", Username: "bea", Name: "Bea", Email: "bea@example.com", EmailVerified: true})
		if status, loc, body := b.get(callback); status != http.StatusSeeOther || loc != "/library" {
			t.Fatalf("callback = %d %q\n%s", status, loc, body)
		}
		if status, _, _ := b.get("/library"); status != http.StatusOK {
			t.Fatalf("library after SSO = %d", status)
		}
	}
	signIn()
	b.post("/signout", nil)
	signIn()

	var names []string
	if err := db.System().Read().Select(t.Context(), &names, `SELECT username FROM users ORDER BY created_at`); err != nil {
		t.Fatal(err)
	}
	if strings.Join(names, ",") != "anna,bea" {
		t.Errorf("users = %v, want anna and one bea", names)
	}

	// A callback without the browser's flow cookie signs nobody in.
	_, authURL, _ := b.post("/auth/oidc/start", nil)
	callback := provider.Authorize(authURL, ssotest.Claims{Subject: "sub-2"})
	other := newApp(t, db, config.Config{})
	other.base = b.base
	if status, _, _ := other.get(callback); status != http.StatusBadRequest {
		t.Errorf("callback in another browser = %d, want 400", status)
	}
}

func TestSignInRateLimit(t *testing.T) {
	b := newApp(t, storetest.SQLite(t), config.Config{})
	b.setup()
	good := url.Values{"username": {"anna"}, "password": {testPassword}}
	// A successful sign-in gives its attempt back: more of them than the
	// smallest burst all pass.
	for range pairBurst + 2 {
		if status, _, body := b.post("/signin", good); status != http.StatusSeeOther {
			t.Fatalf("sign-in = %d\n%s", status, body)
		}
	}
	for range pairBurst {
		if status, _, _ := b.post("/signin", url.Values{"username": {"Anna"}, "password": {"wrong password"}}); status != http.StatusUnauthorized {
			t.Fatalf("wrong password = %d, want 401", status)
		}
	}
	if status, _, body := b.post("/signin", good); status != http.StatusTooManyRequests || !strings.Contains(body, "Too many attempts") {
		t.Errorf("after %d wrong passwords: %d, want 429\n%s", pairBurst, status, body)
	}
	// The address may still try another account.
	if status, _, _ := b.post("/signin", url.Values{"username": {"bob"}, "password": {"wrong password"}}); status != http.StatusUnauthorized {
		t.Errorf("another username = %d, want 401", status)
	}
}

func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	for _, c := range []struct {
		remote string
		xff    []string
		want   string
	}{
		{"203.0.113.5:4711", []string{"1.2.3.4"}, "203.0.113.5"}, // not a proxy: its header is ignored
		{"10.0.0.1:4711", nil, "10.0.0.1"},
		{"10.0.0.1:4711", []string{"198.51.100.7"}, "198.51.100.7"},
		{"[::ffff:10.0.0.1]:4711", []string{"198.51.100.7"}, "198.51.100.7"},
		{"10.0.0.1:4711", []string{"6.6.6.6, 198.51.100.7, 10.0.0.2"}, "198.51.100.7"}, // the client's own entries are ignored
		{"10.0.0.1:4711", []string{"6.6.6.6", "198.51.100.7 , 10.0.0.2"}, "198.51.100.7"},
		{"10.0.0.1:4711", []string{"10.0.0.3, 10.0.0.2"}, "10.0.0.3"},
		{"10.0.0.1:4711", []string{"198.51.100.7, nonsense, 10.0.0.2"}, "10.0.0.2"},
		{"10.0.0.1:4711", []string{"nonsense"}, "10.0.0.1"},
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		r.RemoteAddr = c.remote
		for _, v := range c.xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		if got := clientIP(r, trusted).String(); got != c.want {
			t.Errorf("clientIP(%s, %q) = %s, want %s", c.remote, c.xff, got, c.want)
		}
	}
}

// TestRoutes lists every route. Cross-origin protection covers only the
// non-GET ones, so a route that changes state must appear here with POST;
// the OIDC callback is the one exception (router.callback).
func TestRoutes(t *testing.T) {
	s, err := New(config.Config{}, storetest.SQLite(t), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	r := newRouter()
	s.routes(r)
	want := []string{
		"GET /healthz",
		"GET /readyz",
		"GET /static/",
		"GET /favicon.ico",
		"GET /setup",
		"POST /setup",
		"GET /signin",
		"POST /signin",
		"POST /signout",
		"POST /auth/oidc/start",
		"GET /auth/oidc/callback",
		"GET /{$}",
		"GET /library",
		"GET /search",
		"POST /articles",
		"GET /articles/{id}",
		"POST /articles/{id}/archive",
		"POST /articles/{id}/star",
		"POST /articles/{id}/position",
		"POST /articles/{id}/refetch",
		"POST /articles/{id}/save",
		"POST /articles/{id}/delete",
		"GET /img/{name}",
		"GET /tags",
		"POST /tags/rename",
		"POST /tags/delete",
		"POST /articles/{id}/tags",
		"POST /articles/{id}/tags/remove",
		"GET /feeds",
		"GET /feeds/new",
		"POST /feeds",
		"POST /feeds/archive",
		"GET /feeds/export.opml",
		"POST /feeds/import",
		"GET /feeds/{id}",
		"POST /feeds/{id}",
		"POST /feeds/{id}/archive",
		"POST /feeds/{id}/delete",
		"POST /import/instapaper",
		"GET /feeds/site",
		"POST /feeds/sites",
		"POST /feeds/{id}/rule",
		"GET /articles/{id}/epub",
		"GET /library/unread.epub",
		"POST /account/tokens",
		"POST /account/tokens/{id}/revoke",
		"GET /opds",
		"GET /opds/unread",
		"GET /opds/starred",
		"GET /opds/tags",
		"GET /opds/tags/{tag}",
		"GET /opds/articles/{id}/epub",
		"GET /manifest.webmanifest",
		"GET /save",
		"POST /save",
		"POST /api/articles",
		"POST /mcp",
		"GET /mcp",
		"DELETE /mcp",
		"GET /account",
		"POST /account/reading",
	}
	if !slices.Equal(r.patterns, want) {
		t.Errorf("routes =\n%s\nwant\n%s", strings.Join(r.patterns, "\n"), strings.Join(want, "\n"))
	}
	if want := []string{"GET " + oidcCallbackPath}; !slices.Equal(r.callbacks, want) {
		t.Errorf("state-changing GET routes = %v, want %v", r.callbacks, want)
	}
}

func TestSingleSignOnFailures(t *testing.T) {
	provider := ssotest.New(t)
	db := storetest.SQLite(t)
	b := newApp(t, db, config.Config{OIDC: config.OIDC{
		Issuer: provider.URL, ClientID: ssotest.ClientID, ClientSecret: ssotest.ClientSecret, Name: "Pocket ID",
	}})
	b.setup()
	b.post("/signout", nil)
	bea := ssotest.Claims{Subject: "sub-1", Username: "bea", Email: "bea@example.com"}

	start := func() string {
		t.Helper()
		status, authURL, body := b.post("/auth/oidc/start", nil)
		if status != http.StatusSeeOther {
			t.Fatalf("start = %d\n%s", status, body)
		}
		return authURL
	}
	// refused checks a failed sign-in: the status, nobody signed in, and
	// the password form still on offer.
	refused := func(what string, want, status int, body string) {
		t.Helper()
		if status != want || !strings.Contains(body, `name="password"`) {
			t.Errorf("%s = %d, want %d with the sign-in form\n%s", what, status, want, body)
		}
		if status, _, _ := b.get("/library"); status != http.StatusFound {
			t.Errorf("%s: library = %d, want a redirect to sign in", what, status)
		}
	}

	provider.SetDown(true)
	status, _, body := b.post("/auth/oidc/start", nil)
	refused("provider down", http.StatusServiceUnavailable, status, body)
	provider.SetDown(false)

	callback := provider.Authorize(start(), bea)
	forged, _ := url.Parse(callback)
	q := forged.Query()
	q.Set("state", "forged")
	forged.RawQuery = q.Encode()
	status, _, body = b.get(forged.String())
	refused("wrong state", http.StatusBadRequest, status, body)
	// That attempt spent the flow: the genuine callback is too late.
	status, _, body = b.get(callback)
	refused("second callback", http.StatusBadRequest, status, body)

	callback = provider.Authorize(start(), bea)
	b.wait(oidcCookieAge + time.Minute)
	status, _, body = b.get(callback)
	refused("slow sign-in", http.StatusBadRequest, status, body)

	replayed := bea
	replayed.Nonce = "from-another-flow"
	status, _, body = b.get(provider.Authorize(start(), replayed))
	refused("wrong nonce", http.StatusUnauthorized, status, body)

	status, _, body = b.get(provider.Authorize(start(), ssotest.Claims{Username: "nobody"}))
	refused("token without subject", http.StatusUnauthorized, status, body)

	// An address the provider has not verified is not taken over.
	if status, loc, body := b.get(provider.Authorize(start(), bea)); status != http.StatusSeeOther || loc != "/" {
		t.Fatalf("callback = %d %q\n%s", status, loc, body)
	}
	var users []struct {
		Username string
		Email    *string
	}
	if err := db.System().Read().Select(t.Context(), &users, `SELECT username, email FROM users ORDER BY created_at`); err != nil {
		t.Fatal(err)
	}
	if len(users) != 2 || users[1].Username != "bea" || users[1].Email != nil {
		t.Errorf("users = %+v, want anna and bea without an email", users)
	}
}

func TestSessionCookie(t *testing.T) {
	// Behind TLS termination the cookie is Secure although the request is not.
	base, _ := url.Parse("https://read.example.com")
	b := newApp(t, storetest.SQLite(t), config.Config{BaseURL: base})
	b.setup()
	c := b.cookie(auth.CookieName)
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.MaxAge != int(auth.SessionTTL.Seconds()) {
		t.Errorf("session cookie = %+v", c)
	}

	b = newApp(t, storetest.SQLite(t), config.Config{})
	b.setup()
	if b.cookie(auth.CookieName).Secure {
		t.Error("Secure cookie on plain http: the browser would drop it")
	}
	// Use renews the cookie along with the session.
	b.wait(time.Hour)
	if status, _, _ := b.get("/library"); status != http.StatusOK || b.cookie(auth.CookieName).MaxAge != int(auth.SessionTTL.Seconds()) {
		t.Errorf("library an hour later = %d", status)
	}
	// An expired session signs the browser out and removes its cookie.
	b.wait(auth.SessionTTL + time.Hour)
	if status, loc, _ := b.get("/library"); status != http.StatusFound || loc != "/signin?next=%2Flibrary" || b.cookie(auth.CookieName).MaxAge >= 0 {
		t.Errorf("expired session: %d %q", status, loc)
	}
	if status, _, _ := b.get("/signin", "Cookie", auth.CookieName+"=made-up"); status != http.StatusOK || b.cookie(auth.CookieName).MaxAge >= 0 {
		t.Errorf("unknown session: %d", status)
	}
}

func TestGerman(t *testing.T) {
	b := newApp(t, storetest.SQLite(t), config.Config{})
	b.setup()
	if _, _, body := b.get("/account", "Accept-Language", "de-AT,de;q=0.9,en;q=0.5"); !strings.Contains(body, `lang="de"`) || !strings.Contains(body, "Abmelden") || !strings.Contains(body, "Benutzername") {
		t.Errorf("account in German:\n%s", body)
	}
	b.post("/signout", nil)
	if _, _, body := b.get("/signin", "Accept-Language", "de"); !strings.Contains(body, "Melde dich an") {
		t.Errorf("sign-in in German:\n%s", body)
	}
}
