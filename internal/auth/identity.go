package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/google/uuid"

	"github.com/raphi011/lectern/internal/form"
	"github.com/raphi011/lectern/internal/store"
)

// ErrNoIdentity means the provider's ID token named no issuer or subject.
var ErrNoIdentity = errors.New("auth: identity without issuer or subject")

// ExternalIdentity is a verified OpenID Connect ID token's identity. Only
// Issuer and Subject identify the account; the rest fills in a new one.
type ExternalIdentity struct {
	Issuer   string
	Subject  string
	Username string
	Name     string
	Email    string
}

// SignInExternal starts a session for the account linked to ext, creating
// the account as a member on the first sign-in. Who may sign in is decided
// at the provider: every identity it vouches for gets an account.
//
// Accounts are never matched by email or username: both are whatever their
// owner typed, so matching would let one user claim another's account.
func (s *Service) SignInExternal(ctx context.Context, ext ExternalIdentity, userAgent string) (string, error) {
	if ext.Issuer == "" || ext.Subject == "" {
		return "", ErrNoIdentity
	}
	token, err := s.signInExternal(ctx, ext, userAgent)
	if store.IsUniqueViolation(err) {
		// A concurrent first sign-in of the same identity created the
		// account; this time the lookup finds it.
		token, err = s.signInExternal(ctx, ext, userAgent)
	}
	return token, err
}

func (s *Service) signInExternal(ctx context.Context, ext ExternalIdentity, userAgent string) (string, error) {
	var token string
	err := s.db.System().Tx(ctx, func(ctx context.Context, q store.Querier) error {
		var userID uuid.UUID
		err := q.Get(ctx, &userID, `SELECT user_id FROM user_identities WHERE issuer = ? AND subject = ?`, ext.Issuer, ext.Subject)
		if errors.Is(err, sql.ErrNoRows) {
			userID, err = s.provision(ctx, q, ext)
		}
		if err != nil {
			return err
		}
		token, err = s.createSession(ctx, q, userID, userAgent)
		return err
	})
	return token, err
}

// provision creates the account for a first sign-in and links ext to it.
func (s *Service) provision(ctx context.Context, q store.Querier, ext ExternalIdentity) (uuid.UUID, error) {
	now := s.clock()
	base := usernameFrom(ext)
	name := displayName(ext.Name)
	if name == "" {
		name = base
	}
	errs := form.FieldErrors{}
	checkEmail(errs, "email", ext.Email)
	if len(errs) > 0 {
		ext.Email = ""
	}
	id := store.NewID()
	// The provider's username may be taken by a local account: number it.
	for n := 1; n <= 50; n++ {
		username := base
		if n > 1 {
			suffix := fmt.Sprint(n)
			username = string([]rune(base)[:min(len([]rune(base)), maxUsernameLen-len(suffix))]) + suffix
		}
		ok, err := insertUser(ctx, q, newUser{ID: id, Username: username, Name: name, Email: ext.Email, Role: RoleMember, At: now})
		if err != nil {
			return uuid.Nil, err
		}
		if !ok {
			continue
		}
		_, err = q.Exec(ctx, `INSERT INTO user_identities (issuer, subject, user_id, created_at) VALUES (?, ?, ?, ?)`,
			ext.Issuer, ext.Subject, id, now)
		return id, err
	}
	return uuid.Nil, fmt.Errorf("auth: no free username for %q", base)
}

// displayName makes a provider's name claim fit checkName: no control
// characters, at most maxNameLen runes.
func displayName(s string) string {
	r := []rune(clean(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)))
	return clean(string(r[:min(len(r), maxNameLen)]))
}

// usernameFrom derives a valid username from the provider's claims: the
// preferred username, else the email's local part, else "reader".
func usernameFrom(ext ExternalIdentity) string {
	local, _, _ := strings.Cut(ext.Email, "@")
	for _, candidate := range []string{ext.Username, local} {
		var b strings.Builder
		n := 0
		for _, r := range clean(candidate) {
			if n == maxUsernameLen {
				break
			}
			if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_' || r == '-' {
				b.WriteRune(r)
				n++
			}
		}
		if n >= minUsernameLen {
			return b.String()
		}
	}
	return "reader"
}
