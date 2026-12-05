package auth_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/raphi011/lectern/internal/auth"
	"github.com/raphi011/lectern/internal/form"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/store/storetest"
)

const password = "correct horse battery"

func setup(t *testing.T, svc *auth.Service) string {
	t.Helper()
	res, err := svc.Setup(t.Context(), auth.SetupInput{
		BaseURL: "https://read.example.com", Name: "Anna", Username: "anna", Password: password,
	})
	if err != nil {
		t.Fatal(err)
	}
	return res.Token
}

func countUsers(t *testing.T, db *store.DB) int {
	t.Helper()
	var n int
	if err := db.System().Read().QueryRow(t.Context(), `SELECT count(*) FROM users`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSetupRunsOnce(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		svc := auth.New(db, auth.Config{})
		if need, err := svc.NeedsSetup(ctx); err != nil || !need {
			t.Fatalf("NeedsSetup on an empty database = %v, %v", need, err)
		}

		_, err := svc.Setup(ctx, auth.SetupInput{BaseURL: "read.example.com", Username: "a", Password: "short"})
		var fe form.FieldErrors
		if !errors.As(err, &fe) {
			t.Fatalf("invalid setup: err = %v, want form.FieldErrors", err)
		}
		for _, f := range []string{"base_url", "name", "username", "password"} {
			if fe[f] == "" {
				t.Errorf("no error for %s", f)
			}
		}

		id, _, err := svc.Authenticate(ctx, setup(t, svc))
		if err != nil || !id.IsAdmin() || id.Username != "anna" {
			t.Fatalf("admin session = %+v, %v", id, err)
		}
		if u, err := svc.StoredBaseURL(ctx); err != nil || u.String() != "https://read.example.com" {
			t.Errorf("StoredBaseURL = %v, %v", u, err)
		}

		// A second setup is refused, also by a service that has not cached it.
		for _, s := range []*auth.Service{svc, auth.New(db, auth.Config{})} {
			_, err := s.Setup(ctx, auth.SetupInput{BaseURL: "https://x.example.com", Name: "Eve", Username: "eve", Password: password})
			if !errors.Is(err, auth.ErrSetupDone) {
				t.Errorf("second setup: err = %v, want ErrSetupDone", err)
			}
		}
		if n := countUsers(t, db); n != 1 {
			t.Errorf("users = %d, want 1", n)
		}
	})
}

func TestSignInAndSession(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
		svc := auth.New(db, auth.Config{Now: func() time.Time { return now }})
		setup(t, svc)

		for _, c := range [][2]string{{"anna", "wrong password"}, {"nobody", password}, {"", ""}} {
			if _, err := svc.SignIn(ctx, c[0], c[1], ""); !errors.Is(err, auth.ErrInvalidCredentials) {
				t.Errorf("SignIn(%q): err = %v, want ErrInvalidCredentials", c[0], err)
			}
		}
		// Usernames match whatever their case.
		token, err := svc.SignIn(ctx, "ANNA", password, "test agent")
		if err != nil {
			t.Fatal(err)
		}
		id, refreshed, err := svc.Authenticate(ctx, token)
		if err != nil || refreshed || id.Name != "Anna" {
			t.Fatalf("Authenticate = %+v, %v, %v", id, refreshed, err)
		}

		// Use slides the expiry forward; without use the session ends.
		now = now.Add(auth.SessionTTL - time.Hour)
		if _, refreshed, err := svc.Authenticate(ctx, token); err != nil || !refreshed {
			t.Fatalf("late use: refreshed = %v, err = %v", refreshed, err)
		}
		now = now.Add(auth.SessionTTL - time.Hour)
		if _, _, err := svc.Authenticate(ctx, token); err != nil {
			t.Fatalf("session did not slide: %v", err)
		}
		now = now.Add(auth.SessionTTL + time.Hour)
		if _, _, err := svc.Authenticate(ctx, token); !errors.Is(err, auth.ErrNoSession) {
			t.Errorf("expired session: err = %v, want ErrNoSession", err)
		}

		token, err = svc.SignIn(ctx, "anna", password, "")
		if err != nil {
			t.Fatal(err)
		}
		id, _, _ = svc.Authenticate(ctx, token)
		if err := svc.SignOut(ctx, id.SessionID); err != nil {
			t.Fatal(err)
		}
		if _, _, err := svc.Authenticate(ctx, token); !errors.Is(err, auth.ErrNoSession) {
			t.Errorf("after sign-out: err = %v, want ErrNoSession", err)
		}
	})
}

func TestSignInExternalProvisions(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		svc := auth.New(db, auth.Config{})
		setup(t, svc)

		// The provider's username is the local admin's: the new account is
		// numbered, never merged into the existing one.
		ext := auth.ExternalIdentity{Issuer: "https://id.example.com", Subject: "sub-1", Username: "Anna", Name: "Anna B", Email: "anna@example.com"}
		token, err := svc.SignInExternal(ctx, ext, "")
		if err != nil {
			t.Fatal(err)
		}
		id, _, err := svc.Authenticate(ctx, token)
		if err != nil || id.Username != "Anna2" || id.IsAdmin() || id.Name != "Anna B" || id.Email != "anna@example.com" {
			t.Fatalf("provisioned = %+v, %v", id, err)
		}

		// The same identity signs in as the same account, whatever its claims say now.
		ext.Username, ext.Name = "renamed", "Renamed"
		token, err = svc.SignInExternal(ctx, ext, "")
		if err != nil {
			t.Fatal(err)
		}
		again, _, err := svc.Authenticate(ctx, token)
		if err != nil || again.UserID != id.UserID || again.Username != "Anna2" {
			t.Fatalf("second sign-in = %+v, %v", again, err)
		}
		if n := countUsers(t, db); n != 2 {
			t.Errorf("users = %d, want 2", n)
		}

		// An account made by single sign-on has no password to guess.
		if _, err := svc.SignIn(ctx, "Anna2", "", ""); !errors.Is(err, auth.ErrInvalidCredentials) {
			t.Errorf("password sign-in to an SSO account: err = %v", err)
		}
		if _, err := svc.SignInExternal(ctx, auth.ExternalIdentity{Issuer: "https://id.example.com"}, ""); !errors.Is(err, auth.ErrNoIdentity) {
			t.Errorf("identity without subject: err = %v, want ErrNoIdentity", err)
		}
	})
}

func TestSignInExternalUsernames(t *testing.T) {
	db := storetest.SQLite(t)
	svc := auth.New(db, auth.Config{})
	setup(t, svc)
	for i, c := range []struct {
		ext  auth.ExternalIdentity
		want string
	}{
		{auth.ExternalIdentity{Username: "bob smith!"}, "bobsmith"},
		{auth.ExternalIdentity{Username: "x", Email: "carol.d@example.com"}, "carol.d"},
		{auth.ExternalIdentity{Email: "not an address"}, "notanaddress"},
		{auth.ExternalIdentity{}, "reader"},
		{auth.ExternalIdentity{Username: "abcdefghijklmnopqrstuvwxyz0123456789"}, "abcdefghijklmnopqrstuvwxyz012345"},
		{auth.ExternalIdentity{Username: "abcdefghijklmnopqrstuvwxyz0123456789"}, "abcdefghijklmnopqrstuvwxyz012342"},
	} {
		c.ext.Issuer, c.ext.Subject = "https://id.example.com", string(rune('a'+i))
		token, err := svc.SignInExternal(context.Background(), c.ext, "")
		if err != nil {
			t.Fatalf("%+v: %v", c.ext, err)
		}
		id, _, err := svc.Authenticate(context.Background(), token)
		if err != nil || id.Username != c.want {
			t.Errorf("%+v: username = %q, want %q (%v)", c.ext, id.Username, c.want, err)
		}
		if c.ext.Email == "not an address" && id.Email != "" {
			t.Errorf("invalid email kept: %q", id.Email)
		}
	}
}

func countSessions(t *testing.T, db *store.DB) int {
	t.Helper()
	var n int
	if err := db.System().Read().QueryRow(t.Context(), `SELECT count(*) FROM sessions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSessionEndsAfterMaxAge(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
		svc := auth.New(db, auth.Config{Now: func() time.Time { return now }})
		token := setup(t, svc)

		// Used every 20 days the session never expires, yet it ends.
		for range 4 {
			now = now.Add(20 * 24 * time.Hour)
			if _, _, err := svc.Authenticate(ctx, token); err != nil {
				t.Fatalf("after %v: %v", now, err)
			}
		}
		now = now.Add(20 * 24 * time.Hour)
		if _, _, err := svc.Authenticate(ctx, token); !errors.Is(err, auth.ErrNoSession) {
			t.Fatalf("session older than MaxSessionAge: err = %v, want ErrNoSession", err)
		}

		// The next sign-in removes it, and sessions nobody came back to.
		if _, err := svc.SignIn(ctx, "anna", password, ""); err != nil {
			t.Fatal(err)
		}
		if n := countSessions(t, db); n != 1 {
			t.Errorf("sessions = %d, want only the new one", n)
		}
		now = now.Add(auth.SessionTTL + time.Hour)
		if _, err := svc.SignIn(ctx, "anna", password, ""); err != nil {
			t.Fatal(err)
		}
		if n := countSessions(t, db); n != 1 {
			t.Errorf("sessions = %d, want the expired one gone", n)
		}
	})
}

func TestConcurrentSetup(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		const n = 6
		errs := make([]error, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() {
				// A service of its own, so none has cached that setup is done.
				_, errs[i] = auth.New(db, auth.Config{}).Setup(t.Context(), auth.SetupInput{
					BaseURL: "https://read.example.com", Name: "Anna", Username: fmt.Sprintf("anna%d", i), Password: password,
				})
			})
		}
		wg.Wait()
		won := 0
		for _, err := range errs {
			switch {
			case err == nil:
				won++
			case !errors.Is(err, auth.ErrSetupDone):
				t.Errorf("losing setup: err = %v, want ErrSetupDone", err)
			}
		}
		if users := countUsers(t, db); won != 1 || users != 1 {
			t.Errorf("%d setups succeeded and %d users exist, want 1 and 1", won, users)
		}
	})
}

func TestConcurrentFirstSignInExternal(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		svc := auth.New(db, auth.Config{})
		ext := auth.ExternalIdentity{Issuer: "https://id.example.com", Subject: "sub-1", Username: "bea"}
		const n = 6
		tokens, errs := make([]string, n), make([]error, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() { tokens[i], errs[i] = svc.SignInExternal(t.Context(), ext, "") })
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("sign-in %d: %v", i, err)
			}
			id, _, err := svc.Authenticate(t.Context(), tokens[i])
			if err != nil || id.Username != "bea" {
				t.Errorf("sign-in %d: identity = %+v, %v, want bea", i, id, err)
			}
		}
		if users := countUsers(t, db); users != 1 {
			t.Errorf("users = %d, want 1", users)
		}
	})
}

func TestSignInExternalName(t *testing.T) {
	db := storetest.SQLite(t)
	svc := auth.New(db, auth.Config{})
	token, err := svc.SignInExternal(t.Context(), auth.ExternalIdentity{
		Issuer: "https://id.example.com", Subject: "sub-1", Username: "bea",
		Name: "\tBea\x00\u0085" + strings.Repeat("é", 100),
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	id, _, err := svc.Authenticate(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	if want := "Bea" + strings.Repeat("é", 77); id.Name != want {
		t.Errorf("name = %q (%d runes), want %q", id.Name, utf8.RuneCountInString(id.Name), want)
	}
}

func TestSafeNext(t *testing.T) {
	for next, want := range map[string]string{
		"/library":                     "/library",
		"/library?q=a#top":             "/library?q=a#top",
		"":                             "/",
		"library":                      "/",
		"//evil.example":               "/",
		"/\\evil.example":              "/",
		"/\t/evil.example":             "/",
		"/\n//evil.example":            "/",
		"https:evil.example":           "/",
		"https://evil.example/library": "/",
	} {
		if got := auth.SafeNext(next); got != want {
			t.Errorf("SafeNext(%q) = %q, want %q", next, got, want)
		}
	}
}
