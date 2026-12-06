package article

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/raphi011/lectern/internal/form"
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

// Untag takes a tag off one of the user's articles. The tag itself stays,
// as feeds may still name it.
func Untag(ctx context.Context, sc store.Scoped, id uuid.UUID, name string) error {
	return sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		if _, err := q.Exec(ctx, `DELETE FROM article_tags WHERE user_id = ? AND article_id = ? AND tag_id IN (
				SELECT id FROM tags WHERE user_id = ? AND name_key = ?)`,
			sc.UserID(), id, sc.UserID(), strings.ToLower(name)); err != nil {
			return fmt.Errorf("article: untag: %w", err)
		}
		return nil
	})
}

// TagCount is a tag with the number of saved articles that carry it.
type TagCount struct {
	Name  string `db:"name"`
	Count int    `db:"n"`
}

// TagCounts returns the user's tags that are on a saved article, with how
// many, sorted by name.
func TagCounts(ctx context.Context, sc store.Scoped) ([]TagCount, error) {
	var tags []TagCount
	if err := sc.Read().Select(ctx, &tags, `SELECT t.name, COUNT(*) AS n FROM tags t
		JOIN article_tags at ON at.tag_id = t.id
		JOIN articles a ON a.id = at.article_id
		WHERE t.user_id = ? AND at.user_id = ? AND a.saved_at IS NOT NULL
		GROUP BY t.id, t.name`, sc.UserID(), sc.UserID()); err != nil {
		return nil, fmt.Errorf("article: tag counts: %w", err)
	}
	slices.SortFunc(tags, func(a, b TagCount) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return tags, nil
}

// RenameTag renames one of the user's tags, merging it into the tag that
// already has the new name, if any, and updates feeds that add it. A bad
// name is a form.FieldErrors for field "to".
func RenameTag(ctx context.Context, sc store.Scoped, name, to string, now time.Time) error {
	names, ok := ParseTags(to)
	if !ok || len(names) != 1 {
		return form.FieldErrors{"to": "tags.error.name"}
	}
	to = names[0]
	user, oldKey, newKey := sc.UserID(), strings.ToLower(name), strings.ToLower(to)
	return sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		var old uuid.UUID
		err := q.QueryRow(ctx, `SELECT id FROM tags WHERE user_id = ? AND name_key = ?`, user, oldKey).Scan(&old)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("article: find tag: %w", err)
		}
		if newKey == oldKey {
			if _, err := q.Exec(ctx, `UPDATE tags SET name = ? WHERE user_id = ? AND id = ?`, to, user, old); err != nil {
				return fmt.Errorf("article: rename tag: %w", err)
			}
			return renameFeedTags(ctx, q, user, oldKey, to, now)
		}
		if _, err := q.Exec(ctx, `INSERT INTO tags (id, user_id, name, name_key, created_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (user_id, name_key) DO NOTHING`, store.NewID(), user, to, newKey, store.T(now)); err != nil {
			return fmt.Errorf("article: add tag: %w", err)
		}
		var tag uuid.UUID
		if err := q.QueryRow(ctx, `SELECT id FROM tags WHERE user_id = ? AND name_key = ?`, user, newKey).Scan(&tag); err != nil {
			return fmt.Errorf("article: find tag: %w", err)
		}
		if _, err := q.Exec(ctx, `INSERT INTO article_tags (user_id, article_id, tag_id)
			SELECT user_id, article_id, ? FROM article_tags WHERE user_id = ? AND tag_id = ?
			ON CONFLICT (article_id, tag_id) DO NOTHING`, tag, user, old); err != nil {
			return fmt.Errorf("article: merge tag: %w", err)
		}
		if err := deleteTag(ctx, q, user, old); err != nil {
			return err
		}
		return renameFeedTags(ctx, q, user, oldKey, to, now)
	})
}

// DeleteTag removes one of the user's tags from every article and feed.
func DeleteTag(ctx context.Context, sc store.Scoped, name string, now time.Time) error {
	user, key := sc.UserID(), strings.ToLower(name)
	return sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		var id uuid.UUID
		err := q.QueryRow(ctx, `SELECT id FROM tags WHERE user_id = ? AND name_key = ?`, user, key).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("article: find tag: %w", err)
		}
		if err := deleteTag(ctx, q, user, id); err != nil {
			return err
		}
		return renameFeedTags(ctx, q, user, key, "", now)
	})
}

func deleteTag(ctx context.Context, q store.Querier, user, id uuid.UUID) error {
	if _, err := q.Exec(ctx, `DELETE FROM article_tags WHERE user_id = ? AND tag_id = ?`, user, id); err != nil {
		return fmt.Errorf("article: untag all: %w", err)
	}
	if _, err := q.Exec(ctx, `DELETE FROM tags WHERE user_id = ? AND id = ?`, user, id); err != nil {
		return fmt.Errorf("article: delete tag: %w", err)
	}
	return nil
}

// renameFeedTags replaces the tag with key in the feeds' default tags by
// to, or drops it when to is "", so saved entries follow the change.
func renameFeedTags(ctx context.Context, q store.Querier, user uuid.UUID, key, to string, now time.Time) error {
	var feeds []struct {
		ID   uuid.UUID `db:"id"`
		Tags string    `db:"default_tags"`
	}
	if err := q.Select(ctx, &feeds, `SELECT id, default_tags FROM feeds WHERE user_id = ? AND default_tags <> ''`, user); err != nil {
		return fmt.Errorf("article: feed tags: %w", err)
	}
	for _, f := range feeds {
		names, _ := ParseTags(f.Tags)
		i := slices.IndexFunc(names, func(n string) bool { return strings.ToLower(n) == key })
		if i < 0 {
			continue
		}
		names = slices.Delete(names, i, i+1)
		if to != "" {
			names = slices.Insert(names, i, to)
		}
		names, _ = ParseTags(strings.Join(names, ","))
		if _, err := q.Exec(ctx, `UPDATE feeds SET default_tags = ?, updated_at = ? WHERE user_id = ? AND id = ?`,
			strings.Join(names, ", "), store.T(now), user, f.ID); err != nil {
			return fmt.Errorf("article: update feed tags: %w", err)
		}
	}
	return nil
}
