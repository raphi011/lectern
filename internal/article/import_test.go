package article_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/form"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/store/storetest"
)

func TestParseTags(t *testing.T) {
	got, ok := article.ParseTags(" Go,  go , long   read,,testing ")
	if !ok || !slices.Equal(got, []string{"Go", "long read", "testing"}) {
		t.Errorf("ParseTags = %q, %v", got, ok)
	}
	if _, ok := article.ParseTags("ok, " + strings.Repeat("é", 65)); ok {
		t.Error("over-long tag accepted")
	}
}

const instapaperCSV = "\ufeffURL,Title,Selection,Folder,Timestamp,Tags\n" +
	"https://example.com/a,Alpha,,Unread,1700000000,\"[\"\"go\"\"]\"\n" +
	"https://example.com/b,Beta,,Archive,1700000100,[]\n" +
	"https://example.com/c,,,Recipes,1700000200,\n" +
	"not a link,Bad,,Unread,1700000300,\n"

func TestParseInstapaper(t *testing.T) {
	got, err := article.ParseInstapaper(strings.NewReader(instapaperCSV))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("links = %+v", got)
	}
	if got[0].Title != "Alpha" || got[0].Archived || !slices.Equal(got[0].Tags, []string{"go"}) || got[0].SavedAt.Unix() != 1700000000 {
		t.Errorf("unread link = %+v", got[0])
	}
	if !got[1].Archived || len(got[1].Tags) != 0 {
		t.Errorf("archived link = %+v", got[1])
	}
	if !slices.Equal(got[2].Tags, []string{"Recipes"}) {
		t.Errorf("folder link = %+v", got[2])
	}
	var fe form.FieldErrors
	if _, err := article.ParseInstapaper(strings.NewReader("Name,Size\nx,1\n")); !errors.As(err, &fe) {
		t.Errorf("not an Instapaper export = %v", err)
	}
}

func TestImport(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		svc, _ := newService(t)
		web := newSite(t)
		sc := db.ScopeFor(storetest.NewUser(t, db, "anna"))
		now := time.Now()

		existing, err := svc.Save(ctx, sc, web.URL+"/kept")
		if err != nil {
			t.Fatal(err)
		}
		links := []article.Imported{
			{URL: web.URL + "/new", Title: "New one", SavedAt: now.Add(-48 * time.Hour), Tags: []string{"Recipes"}},
			{URL: web.URL + "/done", SavedAt: now.Add(-72 * time.Hour), Archived: true},
			{URL: web.URL + "/kept", Title: "Ignored", Tags: []string{"recipes"}},
		}
		n, err := article.Import(ctx, sc, links, now)
		if err != nil || n != 2 {
			t.Fatalf("Import = %d, %v", n, err)
		}
		unread, _, _ := article.List(ctx, sc, article.Unread, "", "")
		if len(unread) != 2 || unread[0].ID != existing || unread[1].Title != "New one" ||
			unread[1].FetchStatus != article.Pending || !unread[1].SavedAt.Equal(store.T(now.Add(-48*time.Hour)).Time) {
			t.Fatalf("unread = %+v", unread)
		}
		if archived, _, _ := article.List(ctx, sc, article.Archived, "", ""); len(archived) != 1 {
			t.Errorf("archived = %d", len(archived))
		}
		if tagged, _, _ := article.List(ctx, sc, article.Unread, "RECIPES", ""); len(tagged) != 2 {
			t.Errorf("tagged = %d, want both the new and the kept link", len(tagged))
		}

		// Waiting links are fetched by the background job once settled.
		if due, _ := article.AwaitingFetch(ctx, db.System(), now, 10); len(due) != 0 {
			t.Errorf("due before settling = %v", due)
		}
		due, err := article.AwaitingFetch(ctx, db.System(), now.Add(time.Second), 10)
		if err != nil || len(due) != 2 {
			t.Fatalf("AwaitingFetch = %v, %v", due, err)
		}
		for _, d := range due {
			if err := svc.Refetch(ctx, db.ScopeFor(d.UserID), d.ID); err != nil {
				t.Fatal(err)
			}
		}
		if due, _ := article.AwaitingFetch(ctx, db.System(), time.Now().Add(time.Hour), 10); len(due) != 0 {
			t.Errorf("still waiting after fetching: %v", due)
		}
	})
}
