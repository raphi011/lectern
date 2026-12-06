package article

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/text/unicode/norm"

	"github.com/raphi011/lectern/internal/store"
)

// shortIDLen is the length of a ShortID.
const shortIDLen = 12

// maxSlugLen bounds the title part of an article's address.
const maxSlugLen = 60

// ShortID is the id an article's address shows: the last group of id, 48
// random bits in hex. It is unique per user (index articles_short); two of
// one user's articles sharing it is unlikely enough that the insert of the
// second simply fails.
func ShortID(id uuid.UUID) string {
	return id.String()[36-shortIDLen:]
}

// Path is the address of an article's reader page: its title as a slug,
// then its ShortID. Only the ShortID finds the article (Find), so the
// address keeps working when the title changes. An article not fetched yet
// has its link as title, which makes no slug.
func Path(id uuid.UUID, title string) string {
	if s := slug(title); s != "" && !strings.Contains(title, "://") {
		return "/articles/" + s + "-" + ShortID(id)
	}
	return "/articles/" + ShortID(id)
}

var sharpS = strings.NewReplacer("ß", "ss", "ẞ", "ss")

// slug is title in lower-case ASCII letters and digits, with a hyphen for
// each run of anything else. Accents are dropped; a title in another script
// has no slug.
func slug(title string) string {
	var b strings.Builder
	for _, r := range norm.NFKD.String(sharpS.Replace(title)) {
		switch {
		case r >= 'A' && r <= 'Z':
			r += 'a' - 'A'
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case r > 0x7f:
			// A combining mark or another script: no hyphen, so that
			// "é" becomes "e" and not "e-".
			continue
		default:
			r = '-'
		}
		if r == '-' && (b.Len() == 0 || strings.HasSuffix(b.String(), "-")) {
			continue
		}
		if b.Len() == maxSlugLen {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSuffix(b.String(), "-")
}

// Find returns the id and title of the user's article that ref names: the
// last path element of a Path, whatever its slug says, or a full id.
func Find(ctx context.Context, sc store.Scoped, ref string) (id uuid.UUID, title string, err error) {
	column, key := "id", any(nil)
	if full, err := uuid.Parse(ref); err == nil {
		key = full
	} else {
		short := ref[strings.LastIndexByte(ref, '-')+1:]
		if len(short) != shortIDLen {
			return uuid.Nil, "", ErrNotFound
		}
		column, key = "short_id", short
	}
	err = sc.Read().QueryRow(ctx, `SELECT id, title FROM articles WHERE user_id = ? AND `+column+` = ?`, sc.UserID(), key).Scan(&id, &title)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, "", ErrNotFound
	}
	if err != nil {
		return uuid.Nil, "", fmt.Errorf("article: find: %w", err)
	}
	return id, title, nil
}
