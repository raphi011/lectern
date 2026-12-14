package auth

import (
	"context"
	"database/sql"
	"errors"

	"github.com/google/uuid"

	"github.com/raphi011/lectern/internal/store"
)

// createSession inserts a session for the user and returns its token. The
// database only sees the token's hash. It also deletes every session that
// has ended, since nothing else does.
func (s *Service) createSession(ctx context.Context, q store.Querier, userID uuid.UUID, userAgent string) (string, error) {
	token, hash := newToken()
	now := s.clock()
	if _, err := q.Exec(ctx, `DELETE FROM sessions WHERE expires_at < ? OR created_at <= ?`, now, store.T(now.Add(-MaxSessionAge))); err != nil {
		return "", err
	}
	if _, err := q.Exec(ctx, `INSERT INTO sessions (id, user_id, user_agent, expires_at, last_seen_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		hash, userID, truncate(userAgent, maxUserAgent), store.T(now.Add(SessionTTL)), now, now, now); err != nil {
		return "", err
	}
	_, err := q.Exec(ctx, `UPDATE users SET signed_in_at = ? WHERE id = ?`, now, userID)
	return token, err
}

// SignIn checks the username and password and starts a session. It returns
// ErrInvalidCredentials for an unknown user, a wrong password or an account
// without a password.
func (s *Service) SignIn(ctx context.Context, username, password, userAgent string) (string, error) {
	if !PlausibleCredentials(username, password) {
		return "", ErrInvalidCredentials
	}
	var u struct {
		ID           uuid.UUID
		PasswordHash string
	}
	err := s.db.System().Read().Get(ctx, &u, `SELECT id, password_hash FROM users WHERE username_key = ?`, UsernameKey(username))
	switch {
	case errors.Is(err, sql.ErrNoRows), err == nil && u.PasswordHash == "":
		// Unknown, or an account without a password (SSO only): hash
		// anyway so the answer takes as long as a wrong password.
		_, _ = VerifyPassword(dummyHash, password)
		return "", ErrInvalidCredentials
	case err != nil:
		return "", err
	}
	ok, err := VerifyPassword(u.PasswordHash, password)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrInvalidCredentials
	}

	var token string
	err = s.db.System().Tx(ctx, func(ctx context.Context, q store.Querier) error {
		token, err = s.createSession(ctx, q, u.ID, userAgent)
		return err
	})
	return token, err
}

// sessionRow is the joined row Authenticate loads.
type sessionRow struct {
	ID           string
	UserID       uuid.UUID
	ExpiresAt    store.Time
	LastSeenAt   store.Time
	CreatedAt    store.Time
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

// Authenticate resolves a session token. When the session was last seen more
// than SessionTouchInterval ago its expiry slides forward and refreshed is
// true, so the caller can renew the cookie. It returns ErrNoSession for
// unknown or expired sessions and for those older than MaxSessionAge.
func (s *Service) Authenticate(ctx context.Context, token string) (id *Identity, refreshed bool, err error) {
	if token == "" {
		return nil, false, ErrNoSession
	}
	var row sessionRow
	err = s.db.System().Read().Get(ctx, &row, `
		SELECT s.id, s.user_id, s.expires_at, s.last_seen_at, s.created_at,
		       u.role, u.username, u.name, u.email, u.theme, u.language, u.article_font, u.article_size, u.article_width
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.id = ?`, hashToken(token))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, ErrNoSession
	}
	if err != nil {
		return nil, false, err
	}
	now := s.now()
	if !now.Before(row.ExpiresAt.Time) || now.Sub(row.CreatedAt.Time) >= MaxSessionAge {
		return nil, false, ErrNoSession
	}

	if now.Sub(row.LastSeenAt.Time) >= SessionTouchInterval {
		err := s.db.System().Tx(ctx, func(ctx context.Context, q store.Querier) error {
			at := store.T(now)
			_, err := q.Exec(ctx, `UPDATE sessions SET last_seen_at = ?, expires_at = ?, updated_at = ? WHERE id = ?`,
				at, store.T(now.Add(SessionTTL)), at, row.ID)
			return err
		})
		if err != nil {
			return nil, false, err
		}
		refreshed = true
	}

	return &Identity{
		SessionID:    row.ID,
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
	}, refreshed, nil
}

// SignOut ends the session.
func (s *Service) SignOut(ctx context.Context, sessionID string) error {
	return s.db.System().Tx(ctx, func(ctx context.Context, q store.Querier) error {
		_, err := q.Exec(ctx, `DELETE FROM sessions WHERE id = ?`, sessionID)
		return err
	})
}
