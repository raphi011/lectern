// Package auth owns accounts: first-run setup, passwords, single sign-on,
// sessions, and the HTTP middleware that turns a session cookie into a
// user-scoped request context.
//
// Its tables (users, sessions, user_identities, server_settings) are global
// and accessed through store.DB.System.
package auth

import (
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/raphi011/lectern/internal/i18n"
	"github.com/raphi011/lectern/internal/store"
)

// Durations of the account lifecycle.
const (
	// SessionTTL is how long a session lives after it was last seen.
	SessionTTL = 30 * 24 * time.Hour
	// MaxSessionAge ends a session however often it is used, so an account
	// removed at the single sign-on provider loses access at the latest then.
	MaxSessionAge = 90 * 24 * time.Hour
	// SessionTouchInterval limits how often last_seen_at and expires_at are
	// written for one session, to spare SQLite's single writer.
	SessionTouchInterval = 5 * time.Minute
)

// Errors returned by Service methods. Validation problems are returned as
// FieldErrors instead.
var (
	// ErrInvalidCredentials means the username or password is wrong, or the
	// account has no password. The cases are not distinguished.
	ErrInvalidCredentials = errors.New("auth: invalid username or password")
	// ErrNoSession means the session token is unknown, expired or older than
	// MaxSessionAge.
	ErrNoSession = errors.New("auth: no valid session")
	// ErrSetupDone means first-run setup was attempted after a user exists.
	ErrSetupDone = errors.New("auth: setup already completed")
)

// FieldErrors maps form field names to the message describing what is wrong
// with them. It is returned by methods that validate input.
type FieldErrors map[string]i18n.Key

func (e FieldErrors) Error() string {
	fields := make([]string, 0, len(e))
	for f := range e {
		fields = append(fields, f)
	}
	slices.Sort(fields)
	return "auth: invalid " + strings.Join(fields, ", ")
}

// Fields returns the messages by field.
func (e FieldErrors) Fields() map[string]i18n.Key { return e }

// orNil returns e, or nil when it is empty, so callers can return it as an
// error directly.
func (e FieldErrors) orNil() error {
	if len(e) == 0 {
		return nil
	}
	return e
}

// Role is a user's role on this server.
type Role string

// Roles.
const (
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
)

// Config configures a Service.
type Config struct {
	// Now returns the current time; defaults to time.Now. Tests use it to
	// move the clock.
	Now func() time.Time
	// Log receives errors the middleware cannot return to a caller.
	Log *slog.Logger
	// SecureCookie reports whether the session cookie for r must carry the
	// Secure attribute (base URL or request is https).
	SecureCookie func(r *http.Request) bool
}

// Service implements accounts on top of the store.
type Service struct {
	db     *store.DB
	now    func() time.Time
	log    *slog.Logger
	secure func(*http.Request) bool
	// setupDone caches that a user exists; the first admin is never
	// deleted, so once true it stays true.
	setupDone atomic.Bool
}

// New returns a Service using db.
func New(db *store.DB, cfg Config) *Service {
	s := &Service{db: db, now: cfg.Now, log: cfg.Log, secure: cfg.SecureCookie}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.secure == nil {
		s.secure = func(r *http.Request) bool { return r.TLS != nil }
	}
	return s
}

func (s *Service) clock() store.Time { return store.T(s.now()) }

// Identity is the signed-in user, as loaded from the session for every
// request.
type Identity struct {
	SessionID string
	UserID    uuid.UUID
	Role      Role

	Username string
	Name     string
	Email    string
	Theme    string
	// Language is the user's UI language, or empty to follow the browser.
	Language string
}

// IsAdmin reports whether the user administers this server.
func (id *Identity) IsAdmin() bool { return id.Role == RoleAdmin }
