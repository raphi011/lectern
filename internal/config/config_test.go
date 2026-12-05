package config

import (
	"errors"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(nil, envMap(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DB != "sqlite://data/lectern.db" {
		t.Errorf("DB = %q", cfg.DB)
	}
	if cfg.Listen != ":8080" || cfg.LogFormat != "json" || cfg.LogLevel != slog.LevelInfo {
		t.Errorf("unexpected defaults: %+v", cfg)
	}
	if cfg.BaseURL != nil {
		t.Errorf("BaseURL = %v, want nil", cfg.BaseURL)
	}
}

func TestLoadEnvAndFlags(t *testing.T) {
	env := envMap(map[string]string{
		"LECTERN_DATA_DIR":        "/srv/lectern",
		"LECTERN_BASE_URL":        "https://lectern.example.com/",
		"LECTERN_EXTRA_BASE_URLS": " https://lectern.tail1234.ts.net/, ,http://lectern.lan:8080",
		"LECTERN_TRUSTED_PROXIES": "10.0.0.0/8, 192.168.1.5",
		"LECTERN_LISTEN":          ":9000",
		"LECTERN_CHROME_URL":      "http://chrome:9222",
	})
	cfg, err := Load([]string{"-listen", ":7000"}, env)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DB != "sqlite:///srv/lectern/lectern.db" {
		t.Errorf("DB = %q", cfg.DB)
	}
	if cfg.Listen != ":7000" {
		t.Errorf("flag should override env, Listen = %q", cfg.Listen)
	}
	if got := cfg.BaseURL.String(); got != "https://lectern.example.com" {
		t.Errorf("BaseURL = %q", got)
	}
	var extras []string
	for _, u := range cfg.ExtraBaseURLs {
		extras = append(extras, u.String())
	}
	if got := strings.Join(extras, " "); got != "https://lectern.tail1234.ts.net http://lectern.lan:8080" {
		t.Errorf("ExtraBaseURLs = %q", got)
	}
	if cfg.ChromeURL != "http://chrome:9222" {
		t.Errorf("ChromeURL = %q", cfg.ChromeURL)
	}
	want := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("192.168.1.5/32")}
	if len(cfg.TrustedProxies) != 2 || cfg.TrustedProxies[0] != want[0] || cfg.TrustedProxies[1] != want[1] {
		t.Errorf("TrustedProxies = %v", cfg.TrustedProxies)
	}
}

func TestLoadInvalid(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"relative base url": {"LECTERN_BASE_URL": "lectern.local"},
		"base url path":     {"LECTERN_BASE_URL": "https://example.com/lectern"},
		"base url query":    {"LECTERN_BASE_URL": "https://lectern.example.com/?a=1"},
		"base url userinfo": {"LECTERN_BASE_URL": "https://u:p@lectern.example.com"},
		"extra url path":    {"LECTERN_EXTRA_BASE_URLS": "https://lectern.example.net/lectern"},
		"extra url twice":   {"LECTERN_EXTRA_BASE_URLS": "https://lectern.example.net, http://LECTERN.example.net"},
		"extra url is base": {"LECTERN_BASE_URL": "https://lectern.example.com", "LECTERN_EXTRA_BASE_URLS": "http://lectern.example.com"},
		"bad proxy":         {"LECTERN_TRUSTED_PROXIES": "not-an-ip"},
		"bad log format":    {"LECTERN_LOG_FORMAT": "xml"},
		"bad log level":     {"LECTERN_LOG_LEVEL": "loud"},
		"chrome url scheme": {"LECTERN_CHROME_URL": "chrome:9222"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(nil, envMap(env)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestUsageHidesEnvValues(t *testing.T) {
	env := envMap(map[string]string{"LECTERN_DB": "postgres://u:secretpw@db/lectern"})
	for _, args := range [][]string{{"-h"}, {"-no-such-flag"}} {
		var buf strings.Builder
		_, err := load(args, env, &buf)
		if err == nil {
			t.Fatalf("%v: expected error", args)
		}
		if !strings.Contains(buf.String(), "LECTERN_DB") {
			t.Fatalf("%v: usage not written:\n%s", args, buf.String())
		}
		if strings.Contains(buf.String(), "secretpw") {
			t.Errorf("%v: usage leaks env value:\n%s", args, buf.String())
		}
	}
}

func TestLoadEnvDB(t *testing.T) {
	env := envMap(map[string]string{"LECTERN_DB": "postgres://env/db"})
	cfg, err := Load(nil, env)
	if err != nil || cfg.DB != "postgres://env/db" {
		t.Errorf("DB = %q, err = %v", cfg.DB, err)
	}
	cfg, err = Load([]string{"-db", "postgres://flag/db"}, env)
	if err != nil || cfg.DB != "postgres://flag/db" {
		t.Errorf("flag should override env, DB = %q, err = %v", cfg.DB, err)
	}
}

func TestLoadOIDC(t *testing.T) {
	cfg, err := Load(nil, envMap(nil))
	if err != nil || cfg.OIDC.Enabled() {
		t.Fatalf("OIDC enabled without config: %+v, %v", cfg.OIDC, err)
	}
	cfg, err = Load(nil, envMap(map[string]string{
		"LECTERN_OIDC_ISSUER":        "https://id.example.com",
		"LECTERN_OIDC_CLIENT_ID":     "lectern",
		"LECTERN_OIDC_CLIENT_SECRET": "s3cret",
	}))
	if err != nil {
		t.Fatal(err)
	}
	o := cfg.OIDC
	if !o.Enabled() || o.Issuer != "https://id.example.com" || o.ClientID != "lectern" || o.ClientSecret != "s3cret" || o.Name != "SSO" {
		t.Errorf("OIDC = %+v", o)
	}

	file := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(file, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load([]string{"-oidc-name", "Pocket ID"}, envMap(map[string]string{
		"LECTERN_OIDC_ISSUER":             "https://id.example.com",
		"LECTERN_OIDC_CLIENT_ID":          "lectern",
		"LECTERN_OIDC_CLIENT_SECRET_FILE": file,
	}))
	if err != nil || cfg.OIDC.ClientSecret != "from-file" || cfg.OIDC.Name != "Pocket ID" {
		t.Errorf("OIDC from file = %+v, %v", cfg.OIDC, err)
	}
}

func TestLoadOIDCInvalid(t *testing.T) {
	full := func(extra map[string]string) map[string]string {
		m := map[string]string{
			"LECTERN_OIDC_ISSUER":        "https://id.example.com",
			"LECTERN_OIDC_CLIENT_ID":     "lectern",
			"LECTERN_OIDC_CLIENT_SECRET": "s3cret",
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	for name, env := range map[string]map[string]string{
		"issuer only":       {"LECTERN_OIDC_ISSUER": "https://id.example.com"},
		"no issuer":         {"LECTERN_OIDC_CLIENT_ID": "lectern", "LECTERN_OIDC_CLIENT_SECRET": "s3cret"},
		"no secret":         {"LECTERN_OIDC_ISSUER": "https://id.example.com", "LECTERN_OIDC_CLIENT_ID": "lectern"},
		"secret and file":   full(map[string]string{"LECTERN_OIDC_CLIENT_SECRET_FILE": "/etc/hostname"}),
		"missing file":      {"LECTERN_OIDC_ISSUER": "https://id.example.com", "LECTERN_OIDC_CLIENT_ID": "lectern", "LECTERN_OIDC_CLIENT_SECRET_FILE": "/nonexistent/secret"},
		"relative issuer":   full(map[string]string{"LECTERN_OIDC_ISSUER": "id.example.com"}),
		"issuer with query": full(map[string]string{"LECTERN_OIDC_ISSUER": "https://id.example.com/?x=1"}),
		"blank name":        full(map[string]string{"LECTERN_OIDC_NAME": "   "}),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(nil, envMap(env)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestParseBaseURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://lectern.example.com":       "https://lectern.example.com",
		"https://lectern.example.com/":      "https://lectern.example.com",
		" http://localhost:8080 ":           "http://localhost:8080",
		"https://lectern.example.com:8443/": "https://lectern.example.com:8443",
	} {
		u, err := ParseBaseURL(raw)
		if err != nil || u.String() != want {
			t.Errorf("ParseBaseURL(%q) = %v, %v; want %s", raw, u, err, want)
		}
	}
	for _, raw := range []string{"https://example.com/lectern", "https://example.com/lectern/", "https://example.com//"} {
		if _, err := ParseBaseURL(raw); !errors.Is(err, ErrBaseURLPath) {
			t.Errorf("ParseBaseURL(%q) = %v, want ErrBaseURLPath", raw, err)
		}
	}
	for _, raw := range []string{"", "lectern.local", "ftp://lectern.example.com", "https://lectern.example.com#x", "https://lectern.example.com?", "mailto:a@b"} {
		if _, err := ParseBaseURL(raw); err == nil {
			t.Errorf("ParseBaseURL(%q) succeeded", raw)
		}
	}
}
