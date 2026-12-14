package auth

import (
	"context"
	"time"

	"github.com/raphi011/lectern/internal/form"
	"github.com/raphi011/lectern/internal/store"
)

// SetArticleFont updates only the signed-in reader's preference.
func SetArticleFont(ctx context.Context, sc store.Scoped, font string, now time.Time) error {
	switch font {
	case "literata", "newsreader", "source-serif-4", "source-sans-3":
	default:
		return form.FieldErrors{"article_font": "reading.invalid"}
	}
	return sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		_, err := q.Exec(ctx, "UPDATE users SET article_font = ?, updated_at = ? WHERE id = ?", font, store.T(now), sc.UserID())
		return err
	})
}
