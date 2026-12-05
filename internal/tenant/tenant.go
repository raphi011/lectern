// Package tenant carries the signed-in user through a request context. The
// auth middleware sets it; store.DB.Scope reads it.
package tenant

import (
	"context"

	"github.com/google/uuid"
)

type ctxKey int

const userKey ctxKey = iota

// WithUser returns a context carrying the signed-in user.
func WithUser(ctx context.Context, id uuid.UUID) context.Context {
	return context.WithValue(ctx, userKey, id)
}

// UserID returns the signed-in user, if any.
func UserID(ctx context.Context) (uuid.UUID, bool) {
	id, ok := ctx.Value(userKey).(uuid.UUID)
	return id, ok && id != uuid.Nil
}
