// Package web wires HTTP routes to domain packages and templ components.
package web

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/a-h/templ"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/auth"
	"github.com/raphi011/lectern/internal/chrome"
	"github.com/raphi011/lectern/internal/config"
	"github.com/raphi011/lectern/internal/feed"
	"github.com/raphi011/lectern/internal/fetch"
	"github.com/raphi011/lectern/internal/i18n"
	"github.com/raphi011/lectern/internal/jobs"
	"github.com/raphi011/lectern/internal/sso"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/ui"
)

// Sign-in rate limits. Every attempt spends from three buckets:
//   - per client IP: a burst of 10, then one every 6 s;
//   - per client IP and username: a burst of 5, then one a minute;
//   - per username, from any IP: a burst of 20, then one every 15 s. One IP
//     is held to the slower pair rate, so it cannot keep this bucket empty;
//     locking someone out takes attempts from several addresses.
//
// A successful sign-in gives its attempts back.
const (
	ipBurst        = 10
	ipInterval     = 6 * time.Second
	pairBurst      = 5
	pairInterval   = time.Minute
	userBurst      = 20
	userInterval   = 15 * time.Second
	limiterMaxKeys = 10_000
)

// Server holds the dependencies of the HTTP handlers.
type Server struct {
	cfg  config.Config
	db   *store.DB
	log  *slog.Logger
	csrf *http.CrossOriginProtection
	auth *auth.Service
	// articles saves and fetches articles.
	articles *article.Service
	// feeds follows feeds.
	feeds *feed.Service

	// sso signs users in with the OIDC provider; nil without one.
	sso *sso.Client
	// clock is the current time, for tests; nil means time.Now.
	clock func() time.Time

	ipLimit   *auth.Limiter
	pairLimit *auth.Limiter
	userLimit *auth.Limiter

	// bg tracks the startup provider discovery.
	bg sync.WaitGroup

	// baseURL is the public URL: LECTERN_BASE_URL, or the one stored by setup.
	baseURL atomic.Pointer[url.URL]
	// csp is the Content-Security-Policy every response carries. It is
	// built in New and rebuilt only when SSO discovery finds the provider's
	// authorization endpoint (allowSSOOrigin).
	csp atomic.Pointer[string]
}

// New returns a Server. db must have been migrated with db.Migrate; until
// then /readyz reports not ready. Call LoadSettings before serving so the
// base URL stored by first-run setup is known.
func New(cfg config.Config, db *store.DB, log *slog.Logger) (*Server, error) {
	s := &Server{
		cfg:       cfg,
		db:        db,
		log:       log,
		csrf:      http.NewCrossOriginProtection(),
		ipLimit:   auth.NewLimiter(ipBurst, ipInterval, limiterMaxKeys, nil),
		pairLimit: auth.NewLimiter(pairBurst, pairInterval, limiterMaxKeys, nil),
		userLimit: auth.NewLimiter(userBurst, userInterval, limiterMaxKeys, nil),
	}
	policy := contentSecurityPolicy()
	s.csp.Store(&policy)
	if cfg.OIDC.Enabled() {
		// Until discovery names the authorization endpoint, assume it is on
		// the issuer's origin, as it is with most providers.
		issuer, err := url.Parse(cfg.OIDC.Issuer)
		if err != nil {
			return nil, fmt.Errorf("web: OIDC issuer %q: %w", cfg.OIDC.Issuer, err)
		}
		s.allowSSOOrigin(issuer.Scheme + "://" + issuer.Host)
		s.sso = sso.New(sso.Config{Issuer: cfg.OIDC.Issuer, ClientID: cfg.OIDC.ClientID, ClientSecret: cfg.OIDC.ClientSecret,
			OnDiscover: s.allowSSOOrigin})
	}
	s.auth = auth.New(db, auth.Config{Now: s.now, Log: log, SecureCookie: s.secureCookie})
	var renderer article.Renderer
	if cfg.ChromeURL != "" {
		renderer = chrome.New(cfg.ChromeURL)
	}
	s.useFetcher(fetch.New(), renderer, cfg.DataDir)
	if cfg.BaseURL != nil {
		if err := s.setBaseURL(cfg.BaseURL); err != nil {
			return nil, err
		}
	}
	for _, u := range cfg.ExtraBaseURLs {
		if err := s.AddTrustedOrigin(u.Scheme + "://" + u.Host); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// useFetcher builds the services that fetch from the web.
func (s *Server) useFetcher(f *fetch.Fetcher, renderer article.Renderer, dataDir string) {
	s.articles = article.New(f, renderer, dataDir, s.log, s.now)
	s.feeds = feed.New(f, s.articles, s.log, s.now)
}

// RunJobs starts the background work (polling feeds, fetching imported
// articles) until ctx ends; Wait waits for it. Run it on one replica only.
func (s *Server) RunJobs(ctx context.Context) {
	r := jobs.New(s.db, s.articles, s.feeds, s.log, s.now)
	s.bg.Go(func() { r.Run(ctx) })
}

// now returns the current time.
func (s *Server) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

// Wait blocks until the provider discovery LoadSettings starts and the
// jobs RunJobs starts are done. Call it after the HTTP server has shut
// down and the contexts given to them have ended.
func (s *Server) Wait() { s.bg.Wait() }

// LoadSettings reads server-wide settings saved by first-run setup. When
// LECTERN_BASE_URL is unset, the stored base URL becomes the public URL and a
// trusted origin for cross-origin protection.
func (s *Server) LoadSettings(ctx context.Context) error {
	if s.cfg.BaseURL == nil {
		u, err := s.auth.StoredBaseURL(ctx)
		if err != nil {
			return err
		}
		if u != nil {
			if err := s.setBaseURL(u); err != nil {
				return err
			}
		}
	}
	if s.sso != nil && s.BaseURL() == nil {
		s.log.WarnContext(ctx, "OIDC is configured but no base URL is known, so the SSO button stays hidden; set LECTERN_BASE_URL or finish setup")
	}
	// Discover the provider now, so the policy names its authorization
	// endpoint before the first sign-in (OnDiscover). It runs in the
	// background so a slow provider does not hold up serving; it stops
	// with ctx, and Wait waits for it.
	if s.ssoAvailable() {
		s.bg.Go(func() {
			if err := s.sso.Discover(ctx); err != nil && ctx.Err() == nil {
				s.log.WarnContext(ctx, "oidc: provider discovery failed; retrying at the first sign-in", slog.Any("err", err))
			}
		})
	}
	return nil
}

// allowSSOOrigin rebuilds the content security policy so forms may
// submit, and be redirected, to origin: the SSO provider's authorization
// endpoint.
func (s *Server) allowSSOOrigin(origin string) {
	policy := contentSecurityPolicy(origin)
	s.csp.Store(&policy)
}

func (s *Server) setBaseURL(u *url.URL) error {
	if err := s.AddTrustedOrigin(u.Scheme + "://" + u.Host); err != nil {
		return err
	}
	s.baseURL.Store(u)
	return nil
}

// BaseURL returns the public base URL, or nil before setup when
// LECTERN_BASE_URL is unset.
func (s *Server) BaseURL() *url.URL { return s.baseURL.Load() }

// requestBaseURL returns the public URL r came in on: the extra base URL
// whose host is r's, else the base URL (nil before setup when
// LECTERN_BASE_URL is unset). Links that leave the browser use BaseURL
// instead; this is for flows that must come back to the same
// host, whose cookies are host-only.
func (s *Server) requestBaseURL(r *http.Request) *url.URL {
	for _, u := range s.cfg.ExtraBaseURLs {
		if strings.EqualFold(u.Host, r.Host) {
			return u
		}
	}
	return s.BaseURL()
}

// secureCookie reports whether cookies need the Secure attribute.
func (s *Server) secureCookie(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	u := s.baseURL.Load()
	return u != nil && u.Scheme == "https"
}

// AddTrustedOrigin lets cross-origin writes through when their Origin header
// is exactly origin ("scheme://host[:port]"), e.g. the public base URL behind
// a proxy that rewrites Host. It is safe to call while serving and applies
// to later requests, so first-run setup can add the base URL it stores.
func (s *Server) AddTrustedOrigin(origin string) error {
	if err := s.csrf.AddTrustedOrigin(origin); err != nil {
		return fmt.Errorf("web: trusted origin %q: %w", origin, err)
	}
	return nil
}

// Handler returns the root handler with all middleware applied.
func (s *Server) Handler() http.Handler {
	r := newRouter()
	s.routes(r)

	var h http.Handler = r
	h = noStoreSignedIn(h)
	h = withLocale(h)
	h = s.requireSetup(h)
	h = s.loadToken(h)
	h = skipSession(s.auth.LoadSession, h)
	h = s.csrf.Handler(h)
	h = s.securityHeaders(h)
	h = recoverPanics(s.log, h)
	h = logRequests(s.log, s.cfg.TrustedProxies, r.pattern, h)
	return h
}

// isInfra reports whether a path serves assets or probes, which need no
// session, locale or setup.
func isInfra(path string) bool {
	switch path {
	case "/healthz", "/readyz", "/favicon.ico", "/manifest.webmanifest":
		return true
	}
	return strings.HasPrefix(path, ui.StaticPrefix)
}

// skipSession applies the session middleware mw to every request except
// infrastructure paths, so asset and probe requests don't query the session
// table, and the MCP endpoint, which takes only API tokens.
func skipSession(mw func(http.Handler) http.Handler, next http.Handler) http.Handler {
	wrapped := mw(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isInfra(r.URL.Path) || r.URL.Path == mcpPath {
			next.ServeHTTP(w, r)
			return
		}
		wrapped.ServeHTTP(w, r)
	})
}

// requireSetup sends every page to /setup until the admin account exists.
func (s *Server) requireSetup(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isInfra(r.URL.Path) || r.URL.Path == "/setup" {
			next.ServeHTTP(w, r)
			return
		}
		need, err := s.auth.NeedsSetup(r.Context())
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if need {
			status := http.StatusFound
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				status = http.StatusSeeOther
			}
			http.Redirect(w, r, "/setup", status)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// user wraps handlers that need a signed-in user.
func (s *Server) user(h http.HandlerFunc) http.Handler { return auth.RequireUser(h) }

func (s *Server) routes(r *router) {
	r.read("/healthz", http.HandlerFunc(s.healthz))
	r.read("/readyz", http.HandlerFunc(s.readyz))
	r.read(ui.StaticPrefix, ui.StaticHandler())
	// Browsers request /favicon.ico regardless of <link rel="icon">. The
	// target is content-hashed, so the redirect must not be cached forever.
	r.read("/favicon.ico", http.RedirectHandler(ui.Asset("img/icon.svg"), http.StatusFound))

	// Signed out.
	r.read("/setup", http.HandlerFunc(s.setupPage))
	r.write(http.MethodPost, "/setup", http.HandlerFunc(s.setupSubmit))
	r.read("/signin", http.HandlerFunc(s.signInPage))
	r.write(http.MethodPost, "/signin", http.HandlerFunc(s.signInSubmit))
	r.write(http.MethodPost, "/signout", s.user(s.signOut))
	r.write(http.MethodPost, "/auth/oidc/start", http.HandlerFunc(s.oidcStart))
	r.callback(oidcCallbackPath, http.HandlerFunc(s.oidcCallback))

	// App.
	r.read("/{$}", s.user(http.RedirectHandler("/library", http.StatusFound).ServeHTTP))
	s.articleRoutes(r)
	s.tagRoutes(r)
	s.feedRoutes(r)
	s.exportRoutes(r)
	s.captureRoutes(r)
	s.mcpRoutes(r)
	r.read("/account", s.user(s.accountPage))
	r.write(http.MethodPost, "/account/reading", s.user(s.setReadingPreferences))

	r.fallback(http.HandlerFunc(s.notFound))
}

func (s *Server) accountPage(w http.ResponseWriter, r *http.Request) {
	s.renderAccount(w, r, http.StatusOK, ui.Form{}, "")
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok\n"))
}

// readyz reports whether the database is migrated and reachable. It only
// uses the read pool, so it stays responsive while SQLite's single writer
// connection is busy.
func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if !s.db.Migrated() {
		s.log.WarnContext(ctx, "readyz: migrations not applied")
		http.Error(w, "migrations pending", http.StatusServiceUnavailable)
		return
	}
	if err := s.db.Ping(ctx); err != nil {
		s.log.WarnContext(ctx, "readyz: database unreachable", slog.Any("err", err))
		http.Error(w, "database unreachable", http.StatusServiceUnavailable)
		return
	}
	_, _ = w.Write([]byte("ok\n"))
}

// page returns the document settings for a page: title, active nav entry,
// and the signed-in user's theme.
func (s *Server) page(r *http.Request, title string, nav ui.NavItem) ui.Page {
	p := ui.Page{Title: title, Active: nav}
	if id, ok := auth.FromContext(r.Context()); ok {
		p.ArticleFont = id.ArticleFont
		p.ArticleSize = id.ArticleSize
		p.ArticleWidth = id.ArticleWidth
		p.User = &ui.Viewer{Name: id.Name, Username: id.Username}
		if id.Theme != "system" {
			p.Theme = id.Theme
		}
	}
	return p
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := s.page(r, i18n.T(ctx, "error.notFound.title"), ui.NavNone)
	s.render(w, r, http.StatusNotFound, ui.ErrorPage(p, i18n.T(ctx, "error.notFound.body")))
}

// serverError logs err and answers 500.
func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.ErrorContext(r.Context(), "request failed", slog.String("route", r.Pattern), slog.Any("err", err))
	http.Error(w, i18n.T(r.Context(), "error.internal.title"), http.StatusInternalServerError)
}

// render writes a templ component with the given status. Rendering goes to a
// buffer first so a failed render becomes a clean 500.
func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, c templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	templ.Handler(c,
		templ.WithStatus(status),
		templ.WithErrorHandler(func(r *http.Request, err error) http.Handler {
			s.log.ErrorContext(r.Context(), "render", slog.String("route", r.Pattern), slog.Any("err", err))
			return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, i18n.T(r.Context(), "error.internal.title"), http.StatusInternalServerError)
			})
		}),
	).ServeHTTP(w, r)
}

// seeOther redirects after a successful POST (post/redirect/get).
func seeOther(w http.ResponseWriter, r *http.Request, target string) {
	http.Redirect(w, r, target, http.StatusSeeOther)
}
