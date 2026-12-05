package article

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/raphi011/lectern/internal/store"
)

// maxTagLen bounds a tag name, in characters.
const maxTagLen = 64

// ParseTags splits a comma-separated list into tag names: trimmed, empty
// ones dropped, duplicates (ignoring case) removed. ok is false when a
// name is longer than maxTagLen.
func ParseTags(s string) (names []string, ok bool) {
	seen := map[string]bool{}
	for n := range strings.SplitSeq(s, ",") {
		n = strings.Join(strings.Fields(n), " ")
		if n == "" || seen[strings.ToLower(n)] {
			continue
		}
		if utf8.RuneCountInString(n) > maxTagLen {
			return nil, false
		}
		seen[strings.ToLower(n)] = true
		names = append(names, n)
	}
	return names, true
}

// Tag adds tags to one of the user's articles. Tags it already has are
// kept; names must come from ParseTags.
func Tag(ctx context.Context, sc store.Scoped, id uuid.UUID, names []string, now time.Time) error {
	if len(names) == 0 {
		return nil
	}
	return sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		return addTags(ctx, q, sc.UserID(), id, names, now)
	})
}

func addTags(ctx context.Context, q store.Querier, user, id uuid.UUID, names []string, now time.Time) error {
	for _, n := range names {
		key := strings.ToLower(n)
		if _, err := q.Exec(ctx, `INSERT INTO tags (id, user_id, name, name_key, created_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (user_id, name_key) DO NOTHING`, store.NewID(), user, n, key, store.T(now)); err != nil {
			return fmt.Errorf("article: add tag: %w", err)
		}
		var tag uuid.UUID
		if err := q.QueryRow(ctx, `SELECT id FROM tags WHERE user_id = ? AND name_key = ?`, user, key).Scan(&tag); err != nil {
			return fmt.Errorf("article: find tag: %w", err)
		}
		if _, err := q.Exec(ctx, `INSERT INTO article_tags (user_id, article_id, tag_id)
			SELECT ?, id, ? FROM articles WHERE user_id = ? AND id = ?
			ON CONFLICT (article_id, tag_id) DO NOTHING`, user, tag, user, id); err != nil {
			return fmt.Errorf("article: tag article: %w", err)
		}
	}
	return nil
}

// Tags returns the names of an article's tags, sorted.
func Tags(ctx context.Context, sc store.Scoped, id uuid.UUID) ([]string, error) {
	var names []string
	if err := sc.Read().Select(ctx, &names, `SELECT t.name FROM article_tags at JOIN tags t ON t.id = at.tag_id
		WHERE at.user_id = ? AND at.article_id = ?`, sc.UserID(), id); err != nil {
		return nil, fmt.Errorf("article: tags: %w", err)
	}
	slices.SortFunc(names, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	return names, nil
}

// AllTags returns the names of the user's tags that are on a saved
// article, sorted.
func AllTags(ctx context.Context, sc store.Scoped) ([]string, error) {
	var names []string
	if err := sc.Read().Select(ctx, &names, `SELECT t.name FROM tags t WHERE t.user_id = ? AND EXISTS (
			SELECT 1 FROM article_tags at JOIN articles a ON a.id = at.article_id
			WHERE at.user_id = t.user_id AND at.tag_id = t.id AND a.saved_at IS NOT NULL)`, sc.UserID()); err != nil {
		return nil, fmt.Errorf("article: all tags: %w", err)
	}
	slices.SortFunc(names, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	return names, nil
}
