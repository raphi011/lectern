package article_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/store/storetest"
)

// pages serves /<title> as an article titled title with body text.
func pages(t *testing.T, bodies map[string]string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		title := strings.TrimPrefix(r.URL.Path, "/")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<html><head><title>%s</title></head><body><article><h1>%s</h1><p>%s</p></article></body></html>`,
			title, title, bodies[title])
	}))
	t.Cleanup(s.Close)
	return s
}

func TestSearch(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		svc, _ := newService(t)
		filler := strings.Repeat("Ordinary words about ordinary things fill this paragraph to make it readable. ", 8)
		web := pages(t, map[string]string{
			"Sourdough":  filler + "A starter needs flour, water and patience.",
			"Bread-tips": filler + "Sourdough rises slowly; Brötchen bake fast.",
			"Gardening":  filler + "Tomatoes like sun.",
		})
		anna := db.ScopeFor(storetest.NewUser(t, db, "anna"))
		ben := db.ScopeFor(storetest.NewUser(t, db, "ben"))
		for _, p := range []string{"Sourdough", "Bread-tips", "Gardening"} {
			if _, err := svc.Save(ctx, anna, web.URL+"/"+p); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := svc.Save(ctx, ben, web.URL+"/Sourdough"); err != nil {
			t.Fatal(err)
		}

		titles := func(sc store.Scoped, q string) []string {
			t.Helper()
			got, next, err := article.Search(ctx, sc, q, "")
			if err != nil || next != "" {
				t.Fatalf("search %q: %v, next %q", q, err, next)
			}
			var out []string
			for _, a := range got {
				out = append(out, a.Title)
			}
			return out
		}
		// The title match ranks first; case is ignored.
		if got := titles(anna, "SOURDOUGH"); len(got) != 2 || got[0] != "Sourdough" {
			t.Errorf("sourdough: %v", got)
		}
		// Every word must match.
		if got := titles(anna, "sourdough tomatoes"); len(got) != 0 {
			t.Errorf("two words: %v", got)
		}
		// Query syntax is text, and a query of punctuation finds nothing.
		// Bytes Postgres refuses in text, as a URL can carry them, too.
		for _, q := range []string{`"flour" OR -`, `title:x*`, `-- ""`, "", "flour\x00water", "flour\xffwater"} {
			if _, _, err := article.Search(ctx, anna, q, ""); err != nil {
				t.Errorf("search %q: %v", q, err)
			}
		}
		if got := titles(anna, `flour"`); len(got) != 1 {
			t.Errorf("quote in word: %v", got)
		}
		if got := titles(ben, "tomatoes"); len(got) != 0 {
			t.Errorf("ben finds anna's article: %v", got)
		}
	})
}

func TestSearchPaging(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		svc, _ := newService(t)
		web := newSite(t)
		sc := db.ScopeFor(storetest.NewUser(t, db, "anna"))
		for i := range article.PageSize + 2 {
			if _, err := svc.Save(ctx, sc, fmt.Sprintf("%s/p/%d", web.URL, i)); err != nil {
				t.Fatal(err)
			}
		}
		first, next, err := article.Search(ctx, sc, "afternoon", "")
		if err != nil || len(first) != article.PageSize || next == "" {
			t.Fatalf("first page: %d, %q, %v", len(first), next, err)
		}
		rest, next, err := article.Search(ctx, sc, "afternoon", next)
		if err != nil || len(rest) != 2 || next != "" {
			t.Fatalf("second page: %d, %q, %v", len(rest), next, err)
		}
	})
}
