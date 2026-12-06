package article_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/feed"
	"github.com/raphi011/lectern/internal/form"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/store/storetest"
)

func TestEditTags(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		now := time.Now()
		sc := db.ScopeFor(storetest.NewUser(t, db, "anna"))
		other := db.ScopeFor(storetest.NewUser(t, db, "ben"))
		links := []article.Imported{
			{URL: "https://example.com/a", Title: "A", SavedAt: now, Tags: []string{"Go", "bread"}},
			{URL: "https://example.com/b", Title: "B", SavedAt: now, Tags: []string{"Baking"}},
		}
		if _, err := article.Import(ctx, sc, links, now); err != nil {
			t.Fatal(err)
		}
		if _, err := article.Import(ctx, other, links[:1], now); err != nil {
			t.Fatal(err)
		}
		if _, err := feed.Import(ctx, sc, []feed.Subscription{{URL: "https://example.com/feed", Title: "F"}}, now); err != nil {
			t.Fatal(err)
		}
		feeds, _ := feed.List(ctx, sc)
		if err := feed.Update(ctx, sc, feeds[0].ID, feed.Settings{Tags: "bread, Go"}, now); err != nil {
			t.Fatal(err)
		}
		list, _, _ := article.List(ctx, sc, article.Unread, "", "")
		a := list[1].ID
		if list[1].Title != "A" {
			a = list[0].ID
		}

		if err := article.Untag(ctx, sc, a, "GO"); err != nil {
			t.Fatal(err)
		}
		if tags, _ := article.Tags(ctx, sc, a); !slices.Equal(tags, []string{"bread"}) {
			t.Errorf("after untag = %q", tags)
		}

		// Renaming into an existing tag merges the two.
		if err := article.RenameTag(ctx, sc, "bread", "baking", now); err != nil {
			t.Fatal(err)
		}
		if err := article.RenameTag(ctx, sc, "Baking", "Baking", now); err != nil {
			t.Fatal(err)
		}
		counts, err := article.TagCounts(ctx, sc)
		if err != nil || !slices.Equal(counts, []article.TagCount{{Name: "Baking", Count: 2}}) {
			t.Errorf("counts = %+v, %v", counts, err)
		}
		if f, _ := feed.Get(ctx, sc, feeds[0].ID); f.DefaultTags != "Baking, Go" {
			t.Errorf("feed tags after rename = %q", f.DefaultTags)
		}

		var fe form.FieldErrors
		if err := article.RenameTag(ctx, sc, "Baking", "a, b", now); !errors.As(err, &fe) || fe["to"] == "" {
			t.Errorf("rename to two names = %v", err)
		}
		if err := article.RenameTag(ctx, sc, "nope", "x", now); !errors.Is(err, article.ErrNotFound) {
			t.Errorf("rename unknown = %v", err)
		}

		if err := article.DeleteTag(ctx, sc, "baking", now); err != nil {
			t.Fatal(err)
		}
		if counts, _ := article.TagCounts(ctx, sc); len(counts) != 0 {
			t.Errorf("counts after delete = %+v", counts)
		}
		if f, _ := feed.Get(ctx, sc, feeds[0].ID); f.DefaultTags != "Go" {
			t.Errorf("feed tags after delete = %q", f.DefaultTags)
		}
		// Another user's tags of the same name are untouched.
		if counts, _ := article.TagCounts(ctx, other); len(counts) != 2 {
			t.Errorf("other user's counts = %+v", counts)
		}
	})
}
