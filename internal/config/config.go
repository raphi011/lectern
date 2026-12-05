// Package config loads server configuration from flags and LECTERN_* environment
// variables. Flags take precedence over the environment.
package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Config is the resolved server configuration.
type Config struct {
	// DB is the database URL: sqlite://path or postgres://...
	DB string
	// DataDir holds the SQLite file and stored article files.
	DataDir string
	// Listen is the HTTP listen address.
	Listen string
	// BaseURL is the public URL. Optional until first-run setup stores one.
	BaseURL *url.URL
	// ExtraBaseURLs are further public URLs lectern is reached at, e.g. a
	// tailnet name next to the public one. Single sign-on returns to the
	// one the request came in on; links that leave the browser use BaseURL.
	ExtraBaseURLs []*url.URL
	// TrustedProxies are the networks whose X-Forwarded-For is trusted.
	TrustedProxies []netip.Prefix
	// LogFormat is "json" or "text".
	LogFormat string
	// LogLevel is the minimum log level.
	LogLevel slog.Level
	// OIDC configures single sign-on; without an issuer there is none.
	OIDC OIDC
	// ChromeURL is the DevTools endpoint of a headless Chrome for pages
	// built by scripts, e.g. http://chrome:9222. Empty: none.
	ChromeURL string
}

// OIDC is the OpenID Connect provider users may sign in with, besides
// their password.
type OIDC struct {
	// Issuer is the provider's issuer URL, exactly as its discovery
	// document states it.
	Issuer       string
	ClientID     string
	ClientSecret string
	// Name labels the sign-in button, e.g. "Pocket ID".
	Name string
}

// Enabled reports whether single sign-on is configured.
func (o OIDC) Enabled() bool { return o.Issuer != "" }

// Load parses args (without the program name). Values not given as flags
// are taken from getenv, then from built-in defaults.
//
// Flag defaults are always the literal built-in defaults: environment values
// are applied after parsing, so usage output (-h, bad flags) never shows
// them. LECTERN_DB in particular may carry a password.
func Load(args []string, getenv func(string) string) (Config, error) {
	return load(args, getenv, os.Stderr)
}

// load is Load with usage and flag errors written to out.
func load(args []string, getenv func(string) string, out io.Writer) (Config, error) {
	fs := flag.NewFlagSet("lectern", flag.ContinueOnError)
	fs.SetOutput(out)
	envVars := map[string]string{} // flag name -> environment variable
	str := func(name, envVar, def, usage string) *string {
		envVars[name] = envVar
		return fs.String(name, def, usage+" ("+envVar+")")
	}
	dataDir := str("data-dir", "LECTERN_DATA_DIR", "./data", "data directory")
	db := str("db", "LECTERN_DB", "", "database URL, sqlite://path or postgres://...; default sqlite in data dir")
	listen := str("listen", "LECTERN_LISTEN", ":8080", "listen address")
	baseURL := str("base-url", "LECTERN_BASE_URL", "", "public base URL")
	extraBaseURLs := str("extra-base-urls", "LECTERN_EXTRA_BASE_URLS", "", "comma-separated further public URLs lectern is reached at, e.g. a tailnet name")
	proxies := str("trusted-proxies", "LECTERN_TRUSTED_PROXIES", "", "comma-separated CIDRs of trusted reverse proxies")
	logFormat := str("log-format", "LECTERN_LOG_FORMAT", "json", "log format, json or text")
	logLevel := str("log-level", "LECTERN_LOG_LEVEL", "info", "log level")
	oidcIssuer := str("oidc-issuer", "LECTERN_OIDC_ISSUER", "", "OpenID Connect issuer URL; unset disables single sign-on")
	oidcClientID := str("oidc-client-id", "LECTERN_OIDC_CLIENT_ID", "", "OpenID Connect client ID")
	oidcSecret := str("oidc-client-secret", "LECTERN_OIDC_CLIENT_SECRET", "", "OpenID Connect client secret")
	oidcSecretFile := str("oidc-client-secret-file", "LECTERN_OIDC_CLIENT_SECRET_FILE", "", "file holding the OpenID Connect client secret")
	oidcName := str("oidc-name", "LECTERN_OIDC_NAME", "SSO", "provider name on the sign-in button")
	chromeURL := str("chrome-url", "LECTERN_CHROME_URL", "", "DevTools endpoint of a headless Chrome for pages built by scripts, e.g. http://chrome:9222; it must reach public addresses only")
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if fs.NArg() > 0 {
		return Config{}, fmt.Errorf("unexpected arguments: %v", fs.Args())
	}

	// Flags win over the environment: only fill in flags not given.
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	for name, envVar := range envVars {
		if set[name] {
			continue
		}
		if v := getenv(envVar); v != "" {
			if err := fs.Set(name, v); err != nil {
				return Config{}, fmt.Errorf("%s: %w", envVar, err)
			}
		}
	}

	cfg := Config{
		DataDir:   *dataDir,
		DB:        *db,
		Listen:    *listen,
		LogFormat: *logFormat,
	}
	if cfg.DB == "" {
		cfg.DB = "sqlite://" + filepath.Join(cfg.DataDir, "lectern.db")
	}

	var errs []error
	if *baseURL != "" {
		u, err := ParseBaseURL(*baseURL)
		if err != nil {
			errs = append(errs, err)
		} else {
			cfg.BaseURL = u
		}
	}
	extras, err := parseExtraBaseURLs(*extraBaseURLs, cfg.BaseURL)
	errs = append(errs, err)
	cfg.ExtraBaseURLs = extras
	for p := range strings.SplitSeq(*proxies, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		prefix, err := parsePrefix(p)
		if err != nil {
			errs = append(errs, fmt.Errorf("trusted proxy %q: %w", p, err))
			continue
		}
		cfg.TrustedProxies = append(cfg.TrustedProxies, prefix)
	}
	if cfg.LogFormat != "json" && cfg.LogFormat != "text" {
		errs = append(errs, fmt.Errorf("log format %q: must be json or text", cfg.LogFormat))
	}
	if err := cfg.LogLevel.UnmarshalText([]byte(*logLevel)); err != nil {
		errs = append(errs, fmt.Errorf("log level: %w", err))
	}
	if *oidcIssuer != "" || *oidcClientID != "" || *oidcSecret != "" || *oidcSecretFile != "" {
		o, err := parseOIDC(*oidcIssuer, *oidcClientID, *oidcSecret, *oidcSecretFile, *oidcName)
		errs = append(errs, err)
		cfg.OIDC = o
	}
	if *chromeURL != "" {
		u, err := url.Parse(*chromeURL)
		if err != nil || u.Host == "" || !slices.Contains([]string{"http", "https", "ws", "wss"}, u.Scheme) {
			errs = append(errs, fmt.Errorf("chrome URL %q: must be an absolute http(s) or ws(s) URL", *chromeURL))
		}
		cfg.ChromeURL = *chromeURL
	}
	return cfg, errors.Join(errs...)
}

// parseExtraBaseURLs parses a comma-separated list of further public URLs.
// Requests are matched to them by host, so each host appears once, and
// not as base's.
func parseExtraBaseURLs(list string, base *url.URL) ([]*url.URL, error) {
	var urls []*url.URL
	var errs []error
	hosts := map[string]bool{}
	if base != nil {
		hosts[strings.ToLower(base.Host)] = true
	}
	for raw := range strings.SplitSeq(list, ",") {
		if raw = strings.TrimSpace(raw); raw == "" {
			continue
		}
		u, err := ParseBaseURL(raw)
		if err != nil {
			errs = append(errs, fmt.Errorf("extra %w", err))
			continue
		}
		host := strings.ToLower(u.Host)
		if hosts[host] {
			errs = append(errs, fmt.Errorf("extra base URL %q: host %s is listed twice", raw, u.Host))
			continue
		}
		hosts[host] = true
		urls = append(urls, u)
	}
	return urls, errors.Join(errs...)
}

// parseOIDC validates the single sign-on settings given any of them.
func parseOIDC(issuer, clientID, secret, secretFile, name string) (OIDC, error) {
	var errs []error
	if secret != "" && secretFile != "" {
		errs = append(errs, errors.New("OIDC client secret: set the secret or the secret file, not both"))
	}
	if secretFile != "" {
		b, err := os.ReadFile(secretFile)
		if err != nil {
			errs = append(errs, fmt.Errorf("OIDC client secret file: %w", err))
		}
		secret = strings.TrimSpace(string(b))
	}
	if issuer == "" || clientID == "" || secret == "" {
		errs = append(errs, errors.New("OIDC: set the issuer, client ID and client secret together"))
	}
	if issuer != "" {
		u, err := url.Parse(issuer)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
			errs = append(errs, fmt.Errorf("OIDC issuer %q: must be an absolute http(s) URL without query", issuer))
		}
	}
	name = strings.TrimSpace(name)
	if name == "" {
		errs = append(errs, errors.New("OIDC name: must not be blank"))
	}
	o := OIDC{Issuer: issuer, ClientID: clientID, ClientSecret: secret, Name: name}
	if err := errors.Join(errs...); err != nil {
		return OIDC{}, err
	}
	return o, nil
}

// parsePrefix accepts a CIDR or a single address.
func parsePrefix(s string) (netip.Prefix, error) {
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		return p.Masked(), err
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()), nil
}

// ErrBaseURLPath is returned by ParseBaseURL for a URL with a path. Every
// route, asset and cookie lives at the root, so lectern needs a host of its
// own (a subdomain works) rather than a path under a shared one.
var ErrBaseURLPath = errors.New("must not have a path: serve lectern at the root of its own host, e.g. https://lectern.example.com")

// ParseBaseURL validates and normalises a public base URL: absolute http(s)
// with a host, no credentials, query, fragment or path (a lone trailing
// slash is dropped).
func ParseBaseURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return nil, fmt.Errorf("base URL: %w", err)
	case u.Scheme != "http" && u.Scheme != "https", u.Host == "", u.Opaque != "":
		return nil, fmt.Errorf("base URL %q: must be an absolute http(s) URL", raw)
	case u.User != nil, u.RawQuery != "", u.ForceQuery, u.Fragment != "":
		return nil, fmt.Errorf("base URL %q: must not have credentials, a query or a fragment", raw)
	case u.Path != "" && u.Path != "/":
		return nil, fmt.Errorf("base URL %q: %w", raw, ErrBaseURLPath)
	}
	u.Path, u.RawPath = "", ""
	return u, nil
}
