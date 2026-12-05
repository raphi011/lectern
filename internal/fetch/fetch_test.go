package fetch_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/raphi011/lectern/internal/fetch"
)

func TestPublicAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"93.184.215.14:443":           true,
		"93.184.215.14:80":            true,
		"[2606:2800:21f:cb07::1]:443": true,
		"93.184.215.14:8080":          false,
		"127.0.0.1:80":                false,
		"10.1.2.3:80":                 false,
		"172.16.0.1:80":               false,
		"192.168.1.1:443":             false,
		"169.254.169.254:80":          false,
		"100.64.0.1:80":               false,
		"0.1.2.3:80":                  false,
		"224.0.0.1:80":                false,
		"255.255.255.255:80":          false,
		"[::1]:443":                   false,
		"[fd00::1]:443":               false,
		"[fe80::1]:443":               false,
		"[::ffff:127.0.0.1]:443":      false,
		"[::ffff:93.184.215.14]:443":  false,
		"[64:ff9b::7f00:1]:443":       false,
		"[2002:7f00:1::]:443":         false,
		"[::]:443":                    false,
	} {
		if got := fetch.PublicAddr(netip.MustParseAddrPort(addr)); got != want {
			t.Errorf("%s: %v, want %v", addr, got, want)
		}
	}
}

// fetcher allows dialling only the given test servers.
func fetcher(t *testing.T, timeout time.Duration, allow ...*httptest.Server) *fetch.Fetcher {
	t.Helper()
	ports := map[uint16]bool{}
	for _, s := range allow {
		u, _ := url.Parse(s.URL)
		p, _ := strconv.Atoi(u.Port())
		ports[uint16(p)] = true
	}
	return fetch.New().AllowForTest(func(ap netip.AddrPort) bool {
		return ap.Addr().IsLoopback() && ports[ap.Port()]
	}, timeout)
}

func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

func TestGetPage(t *testing.T) {
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/post", http.StatusFound)
		case "/post":
			if r.Header.Get("User-Agent") == "" {
				t.Error("no user agent")
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<h1>Post</h1>"))
		}
	})
	res, err := fetcher(t, 0, s).Get(t.Context(), s.URL+"/start", fetch.Page)
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Body) != "<h1>Post</h1>" || res.URL.Path != "/post" || !strings.HasPrefix(res.ContentType, "text/html") {
		t.Errorf("got %+v", res)
	}
}

func TestGetBlocksPrivateAddresses(t *testing.T) {
	s := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("secret")) })
	f := fetch.New() // the real check: loopback is refused
	u, _ := url.Parse(s.URL)
	for _, target := range []string{
		s.URL,
		"http://localhost:" + u.Port() + "/", // resolved, then refused at dial
		"http://[::1]:" + u.Port() + "/",
	} {
		if _, err := f.Get(t.Context(), target, fetch.Page); !errors.Is(err, fetch.ErrBlockedAddress) {
			t.Errorf("%s: %v, want ErrBlockedAddress", target, err)
		}
	}
	for _, bad := range []string{"ftp://example.com/", "file:///etc/passwd", "/relative", "http://user:pw@example.com/", "javascript:alert(1)"} {
		if _, err := f.Get(t.Context(), bad, fetch.Page); !errors.Is(err, fetch.ErrBadURL) {
			t.Errorf("%s: %v, want ErrBadURL", bad, err)
		}
	}
}

// A redirect is checked like the first request: an allowed server can't
// bounce the fetch to an internal one.
func TestGetRechecksRedirects(t *testing.T) {
	internal := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("metadata")) })
	public := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/internal":
			http.Redirect(w, r, internal.URL+"/latest", http.StatusFound)
		case "/scheme":
			http.Redirect(w, r, "file:///etc/passwd", http.StatusFound)
		default: // a loop
			n, _ := strconv.Atoi(r.URL.Query().Get("n"))
			http.Redirect(w, r, "/loop?n="+strconv.Itoa(n+1), http.StatusFound)
		}
	})
	f := fetcher(t, 0, public)
	for path, want := range map[string]error{
		"/internal": fetch.ErrBlockedAddress,
		"/scheme":   fetch.ErrBadURL,
		"/loop":     fetch.ErrTooManyRedirects,
	} {
		if _, err := f.Get(t.Context(), public.URL+path, fetch.Page); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", path, err, want)
		}
	}
}

func TestGetLimits(t *testing.T) {
	big := strings.Repeat("x", fetch.MaxPageBytes+1)
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/big":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(big))
		case "/chunked-big": // no Content-Length
			w.Header().Set("Content-Type", "text/html")
			for range 6 {
				_, _ = w.Write([]byte(strings.Repeat("y", 1<<20)))
				w.(http.Flusher).Flush()
			}
		case "/pdf":
			w.Header().Set("Content-Type", "application/pdf")
		case "/missing":
			http.NotFound(w, r)
		case "/slow":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		case "/photo":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("\xff\xd8"))
		}
	})
	f := fetcher(t, 300*time.Millisecond, s)
	for path, want := range map[string]error{
		"/big":         fetch.ErrTooLarge,
		"/chunked-big": fetch.ErrTooLarge,
		"/pdf":         fetch.ErrContentType,
		"/slow":        context.DeadlineExceeded,
	} {
		if _, err := f.Get(t.Context(), s.URL+path, fetch.Page); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", path, err, want)
		}
	}
	var se *fetch.StatusError
	if _, err := f.Get(t.Context(), s.URL+"/missing", fetch.Page); !errors.As(err, &se) || se.Code != 404 {
		t.Errorf("/missing: %v", err)
	}
	if _, err := f.Get(t.Context(), s.URL+"/photo", fetch.Page); !errors.Is(err, fetch.ErrContentType) {
		t.Errorf("photo as page: %v", err)
	}
	if res, err := f.Get(t.Context(), s.URL+"/photo", fetch.Image); err != nil || len(res.Body) != 2 {
		t.Errorf("photo: %v", err)
	}
}

func TestGetIfChanged(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Last-Modified", "Sat, 05 Dec 2026 10:00:00 GMT")
		_, _ = w.Write([]byte("<rss></rss>"))
	}))
	defer s.Close()
	f := fetcher(t, 0, s)

	res, err := f.Get(t.Context(), s.URL, fetch.Feed)
	if err != nil {
		t.Fatal(err)
	}
	if res.Validators.ETag != `"v1"` || res.Validators.LastModified == "" {
		t.Errorf("validators = %+v", res.Validators)
	}
	if _, err := f.GetIfChanged(t.Context(), s.URL, fetch.Feed, res.Validators); !errors.Is(err, fetch.ErrNotModified) {
		t.Errorf("unchanged = %v, want ErrNotModified", err)
	}
	if _, err := f.Get(t.Context(), s.URL, fetch.Page); !errors.Is(err, fetch.ErrContentType) {
		t.Errorf("feed as page = %v, want ErrContentType", err)
	}
}
