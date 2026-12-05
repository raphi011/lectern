package extract_test

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/raphi011/lectern/internal/extract"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// TestGolden extracts every testdata/*.html page and compares the result
// with its .golden file. Run with -update after an intended change.
func TestGolden(t *testing.T) {
	pages, _ := filepath.Glob("testdata/*.html")
	if len(pages) == 0 {
		t.Fatal("no fixture pages")
	}
	for _, page := range pages {
		name := strings.TrimSuffix(filepath.Base(page), ".html")
		t.Run(name, func(t *testing.T) {
			body, err := os.ReadFile(page)
			if err != nil {
				t.Fatal(err)
			}
			pageURL, _ := url.Parse("https://example.com/posts/" + name)
			var seen []string
			a, err := extract.Page(body, "text/html", pageURL, func(urls []string) map[string]string {
				seen = urls
				local := map[string]string{}
				for i, u := range urls {
					local[u] = fmt.Sprintf("/img/%d.jpg", i)
				}
				return local
			})
			if err != nil {
				t.Fatal(err)
			}
			got := fmt.Sprintf("title: %s\nsite: %s\nauthor: %s\nexcerpt: %s\npublished: %v\nwords: %d\nimages: %q\n---\n%s\n",
				a.Title, a.Site, a.Author, a.Excerpt, a.Published, a.WordCount, seen, a.Markdown)
			golden := strings.TrimSuffix(page, ".html") + ".golden"
			if *update {
				if err := os.WriteFile(golden, []byte(got), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Errorf("extracted article differs from %s:\n%s", golden, got)
			}
		})
	}
}

// Images the callback does not return are removed rather than left
// pointing at the original site.
func TestImagesDropped(t *testing.T) {
	body, _ := os.ReadFile("testdata/blog.html")
	pageURL, _ := url.Parse("https://example.com/posts/blog")
	a, err := extract.Page(body, "text/html", pageURL, func([]string) map[string]string { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(a.Markdown, "![") {
		t.Errorf("images kept:\n%s", a.Markdown)
	}
}

func TestNoContent(t *testing.T) {
	pageURL, _ := url.Parse("https://example.com/")
	_, err := extract.Page([]byte("<html><body></body></html>"), "text/html", pageURL, nil)
	if !errors.Is(err, extract.ErrNoContent) {
		t.Errorf("empty page: %v, want ErrNoContent", err)
	}
}
