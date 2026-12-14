package auth

import (
	"context"
	"time"

	"github.com/raphi011/lectern/internal/form"
	"github.com/raphi011/lectern/internal/store"
)

// SetReadingPreferences updates only the signed-in reader's preference.
func SetReadingPreferences(ctx context.Context, sc store.Scoped, font, size, width string, now time.Time) error {
	switch font {
	case "literata", "newsreader", "source-serif-4", "source-sans-3":
	default:
		return form.FieldErrors{"article_font": "reading.invalid"}
	}
	switch size {
	case "small", "standard", "large", "largest":
	default:
		return form.FieldErrors{"article_size": "reading.invalidSize"}
	}
	switch width {
	case "narrow", "standard", "wide":
	default:
		return form.FieldErrors{"article_width": "reading.invalidWidth"}
	}
	return sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		_, err := q.Exec(ctx, `UPDATE users SET article_font = ?, article_size = ?, article_width = ?, updated_at = ?
   WHERE id = ?`, font, size, width, store.T(now), sc.UserID())
		return err
	})
}
