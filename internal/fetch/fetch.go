// Package fetch gets pages and images from the public internet only. It is
// the one way article content enters the server, so it guards against
// server-side request forgery: the address actually dialled is checked (so
// DNS rebinding cannot slip past), redirects are re-checked, and bodies and
// time are capped. Ported from mise's internal/ai/fetch.go.
package fetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Limits.
const (
	// MaxPageBytes caps a fetched page; MaxImageBytes an image (a product
	// decision: 10 MB, no resizing).
	MaxPageBytes  = 5 << 20
	MaxImageBytes = 10 << 20
	fetchTimeout  = 15 * time.Second
	maxRedirects  = 5
	userAgent     = "Mozilla/5.0 (compatible; Lectern/1; +https://github.com/raphi011/lectern)"
)

// Fetch errors.
var (
	// ErrBadURL: not an absolute http or https URL.
	ErrBadURL = errors.New("fetch: not an http or https URL")
	// ErrBlockedAddress: the host resolves to a loopback, private,
	// link-local or otherwise non-public address, or the port is not 80
	// or 443.
	ErrBlockedAddress = errors.New("fetch: address not allowed")
	// ErrTooLarge: the body exceeds the limit.
	ErrTooLarge = errors.New("fetch: response too large")
	// ErrContentType: not a page (or not an image, for images).
	ErrContentType = errors.New("fetch: unsupported content type")
	// ErrTooManyRedirects: more than five redirects.
	ErrTooManyRedirects = errors.New("fetch: too many redirects")
	// ErrNotModified: the server answered 304 to a conditional request.
	ErrNotModified = errors.New("fetch: not modified")
	// errNetwork wraps network failures.
	errNetwork = errors.New("fetch: network")
)

// StatusError is a response with a status other than 200.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return "fetch: HTTP status " + strconv.Itoa(e.Code) }

// Kind is what a fetch expects.
type Kind int

// Kinds.
const (
	Page Kind = iota
	Image
	// Feed is an RSS or Atom document, or a page that may advertise one.
	Feed
)

// Validators are what a response said about its version, sent back on
// the next request so an unchanged resource answers 304.
type Validators struct {
	ETag         string
	LastModified string
}

// Result is a fetched body.
type Result struct {
	// URL is the final URL after redirects.
	URL         *url.URL
	ContentType string
	Body        []byte
	Validators  Validators
}

// Fetcher fetches from public addresses only. It must never be pointed at
// anything on the local network.
type Fetcher struct {
	client *http.Client
	// allowed decides whether an address may be dialled.
	allowed func(netip.AddrPort) bool
	// timeout bounds a whole fetch, redirects and body included.
	timeout time.Duration
}

// New returns a Fetcher.
func New() *Fetcher {
	f := &Fetcher{allowed: publicAddr, timeout: fetchTimeout}
	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !f.allowed(ap) {
				return fmt.Errorf("%w: %s", ErrBlockedAddress, address)
			}
			return nil
		},
	}
	f.client = &http.Client{
		Transport: &http.Transport{
			Proxy:                  nil, // a proxy would dial for us, unchecked
			DialContext:            dialer.DialContext,
			ForceAttemptHTTP2:      true,
			TLSHandshakeTimeout:    10 * time.Second,
			ResponseHeaderTimeout:  10 * time.Second,
			MaxResponseHeaderBytes: 64 << 10,
			MaxIdleConns:           10,
			IdleConnTimeout:        30 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return ErrTooManyRedirects
			}
			return checkURL(req.URL)
		},
	}
	return f
}

// AllowForTest lets f dial addresses allowed by fn and sets a shorter
// timeout when non-zero. Tests serve pages from loopback on random ports,
// which the fetcher refuses; never call it outside tests.
func (f *Fetcher) AllowForTest(fn func(netip.AddrPort) bool, timeout time.Duration) *Fetcher {
	f.allowed = fn
	if timeout > 0 {
		f.timeout = timeout
	}
	return f
}

// Get fetches rawURL, expecting a page (HTML or XHTML), an image or a
// feed.
func (f *Fetcher) Get(ctx context.Context, rawURL string, kind Kind) (Result, error) {
	return f.GetIfChanged(ctx, rawURL, kind, Validators{})
}

// GetIfChanged is Get as a conditional request: it returns ErrNotModified
// when the server says the resource is unchanged since v.
func (f *Fetcher) GetIfChanged(ctx context.Context, rawURL string, kind Kind, v Validators) (Result, error) {
	u, err := ParseURL(rawURL)
	if err != nil {
		return Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Result{}, ErrBadURL
	}
	req.Header.Set("User-Agent", userAgent)
	if v.ETag != "" {
		req.Header.Set("If-None-Match", v.ETag)
	}
	if v.LastModified != "" {
		req.Header.Set("If-Modified-Since", v.LastModified)
	}
	limit := int64(MaxPageBytes)
	switch kind {
	case Image:
		limit = MaxImageBytes
		req.Header.Set("Accept", "image/avif,image/webp,image/png,image/jpeg,image/gif,image/svg+xml;q=0.9,*/*;q=0.1")
	case Feed:
		req.Header.Set("Accept", "application/rss+xml,application/atom+xml,application/xml;q=0.9,text/xml;q=0.9,text/html;q=0.5,*/*;q=0.1")
	default:
		req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.1")
	}
	res, err := f.client.Do(req)
	if err != nil {
		return Result{}, unwrap(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusNotModified && (v.ETag != "" || v.LastModified != "") {
		return Result{}, ErrNotModified
	}
	if res.StatusCode != http.StatusOK {
		return Result{}, &StatusError{Code: res.StatusCode}
	}
	ct := res.Header.Get("Content-Type")
	if !acceptable(ct, kind) {
		return Result{}, fmt.Errorf("%w: %q", ErrContentType, ct)
	}
	if res.ContentLength > limit {
		return Result{}, ErrTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return Result{}, unwrap(err)
	}
	if int64(len(body)) > limit {
		return Result{}, ErrTooLarge
	}
	return Result{URL: res.Request.URL, ContentType: ct, Body: body, Validators: Validators{
		ETag: res.Header.Get("ETag"), LastModified: res.Header.Get("Last-Modified"),
	}}, nil
}

// unwrap surfaces the sentinel errors from inside url.Error and
// net.OpError.
func unwrap(err error) error {
	for _, target := range []error{ErrBlockedAddress, ErrBadURL, ErrTooManyRedirects} {
		if errors.Is(err, target) {
			return fmt.Errorf("%w: %w", target, err)
		}
	}
	return fmt.Errorf("%w: %w", errNetwork, err)
}

// ParseURL accepts an absolute http or https URL without credentials. The
// port is checked when dialling, with the address.
func ParseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, ErrBadURL
	}
	if err := checkURL(u); err != nil {
		return nil, err
	}
	return u, nil
}

func checkURL(u *url.URL) error {
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return ErrBadURL
	}
	return nil
}

// ImageTypes are the image media types fetched and served, with the file
// extension they are stored under.
var ImageTypes = map[string]string{
	"image/jpeg":    ".jpg",
	"image/png":     ".png",
	"image/gif":     ".gif",
	"image/webp":    ".webp",
	"image/avif":    ".avif",
	"image/svg+xml": ".svg",
}

// acceptable reports whether a content type fits the kind of fetch.
func acceptable(contentType string, kind Kind) bool {
	mt, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	switch kind {
	case Image:
		_, ok := ImageTypes[mt]
		return ok
	case Feed:
		return FeedType(mt) || mt == "text/html" || mt == "application/xhtml+xml"
	}
	return mt == "text/html" || mt == "application/xhtml+xml"
}

// FeedType reports whether a media type may hold an RSS or Atom document.
// Many servers send feeds as plain XML.
func FeedType(mediaType string) bool {
	switch mediaType {
	case "application/rss+xml", "application/atom+xml", "application/rdf+xml", "application/xml", "text/xml":
		return true
	}
	return false
}

// Special-purpose ranges that IsGlobalUnicast and IsPrivate let through.
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),      // "this network"
	netip.MustParsePrefix("100.64.0.0/10"),  // CGNAT, also Tailscale
	netip.MustParsePrefix("192.0.0.0/24"),   // IETF protocol assignments
	netip.MustParsePrefix("198.18.0.0/15"),  // benchmarking
	netip.MustParsePrefix("240.0.0.0/4"),    // reserved, broadcast
	netip.MustParsePrefix("64:ff9b::/96"),   // NAT64: embeds an IPv4 address
	netip.MustParsePrefix("64:ff9b:1::/48"), // local NAT64
	netip.MustParsePrefix("2001::/32"),      // Teredo: embeds an IPv4 address
	netip.MustParsePrefix("2002::/16"),      // 6to4: embeds an IPv4 address
	netip.MustParsePrefix("100::/64"),       // discard
}

// publicAddr allows public unicast addresses on ports 80 and 443.
func publicAddr(ap netip.AddrPort) bool {
	if p := ap.Port(); p != 80 && p != 443 {
		return false
	}
	a := ap.Addr()
	if a.Is4In6() || a.Zone() != "" {
		return false
	}
	if !a.IsGlobalUnicast() || a.IsPrivate() {
		return false // loopback, link-local, multicast, unspecified, RFC 1918, ULA
	}
	for _, p := range blockedPrefixes {
		if p.Contains(a) {
			return false
		}
	}
	return true
}
