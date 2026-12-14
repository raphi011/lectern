package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/raphi011/lectern/internal/form"
	"github.com/raphi011/lectern/internal/store"
)

// ErrNoToken means an API token is unknown or was revoked.
var ErrNoToken = errors.New("auth: no such token")

// tokenTouchInterval is how stale a token's last use may get before
// AuthenticateToken writes it again, so polling clients don't write on
// every request.
const tokenTouchInterval = time.Hour

// Token is an API token as its owner sees it: never the secret itself.
type Token struct {
	ID         uuid.UUID   `db:"id"`
	Name       string      `db:"name"`
	LastUsedAt *store.Time `db:"last_used_at"`
	CreatedAt  store.Time  `db:"created_at"`
}

// CreateToken makes an API token for the user and returns its secret,
// which is shown once and stored only as a hash. name says what it is for
// (field "name").
func CreateToken(ctx context.Context, sc store.Scoped, name string, now time.Time) (string, error) {
	name = clean(name)
	errs := form.FieldErrors{}
	checkName(errs, "name", name)
	if len(errs) > 0 {
		return "", errs
	}
	token, hash := newToken()
	err := sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO api_tokens (id, user_id, name, token_hash, created_at) VALUES (?, ?, ?, ?, ?)`,
			store.NewID(), sc.UserID(), name, hash, store.T(now))
		return err
	})
	if err != nil {
		return "", fmt.Errorf("auth: create token: %w", err)
	}
	return token, nil
}

// Tokens returns the user's API tokens, newest first.
func Tokens(ctx context.Context, sc store.Scoped) ([]Token, error) {
	var ts []Token
	if err := sc.Read().Select(ctx, &ts, `SELECT id, name, last_used_at, created_at FROM api_tokens
		WHERE user_id = ? ORDER BY created_at DESC, id DESC`, sc.UserID()); err != nil {
		return nil, fmt.Errorf("auth: tokens: %w", err)
	}
	return ts, nil
}

// RevokeToken deletes one of the user's API tokens.
func RevokeToken(ctx context.Context, sc store.Scoped, id uuid.UUID) error {
	return sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		res, err := q.Exec(ctx, `DELETE FROM api_tokens WHERE user_id = ? AND id = ?`, sc.UserID(), id)
		if err != nil {
			return fmt.Errorf("auth: revoke token: %w", err)
		}
		if n, err := res.RowsAffected(); err == nil && n == 0 {
			return ErrNoToken
		}
		return err
	})
}

// AuthenticateToken resolves an API token to its owner. The identity has
// no session. It returns ErrNoToken for an unknown token, and for any
// token once its owner has not signed in for MaxSessionAge: that is what
// ends access for an account removed at the single sign-on provider, as it
// does for sessions.
func (s *Service) AuthenticateToken(ctx context.Context, token string) (*Identity, error) {
	if token == "" {
		return nil, ErrNoToken
	}
	var row struct {
		ID           uuid.UUID
		LastUsedAt   *store.Time
		SignedInAt   *store.Time
		UserID       uuid.UUID
		Role         Role
		Username     string
		Name         string
		Email        *string
		Theme        string
		ArticleFont  string
		ArticleSize  string
		ArticleWidth string
		Language     *string
	}
	err := s.db.System().Read().Get(ctx, &row, `
		SELECT t.id, t.last_used_at, u.signed_in_at, t.user_id, u.role, u.username, u.name, u.email, u.theme, u.language, u.article_font, u.article_size, u.article_width
		FROM api_tokens t
		JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = ?`, hashToken(token))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoToken
	}
	if err != nil {
		return nil, err
	}
	now := s.now()
	if row.SignedInAt == nil || now.Sub(row.SignedInAt.Time) >= MaxSessionAge {
		return nil, ErrNoToken
	}
	if row.LastUsedAt == nil || now.Sub(row.LastUsedAt.Time) >= tokenTouchInterval {
		err := s.db.System().Tx(ctx, func(ctx context.Context, q store.Querier) error {
			_, err := q.Exec(ctx, `UPDATE api_tokens SET last_used_at = ? WHERE id = ?`, store.T(now), row.ID)
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return &Identity{
		UserID:       row.UserID,
		Role:         row.Role,
		Username:     row.Username,
		Name:         row.Name,
		Email:        deref(row.Email),
		Theme:        row.Theme,
		ArticleFont:  row.ArticleFont,
		ArticleSize:  row.ArticleSize,
		ArticleWidth: row.ArticleWidth,
		Language:     deref(row.Language),
	}, nil
}
