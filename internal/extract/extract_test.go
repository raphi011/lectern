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

// Titles and bylines wrapped across lines in the markup come out on one.
func TestOneLine(t *testing.T) {
	page := `<html><head><meta property="og:title" content="Durable workflows
	- Blog"><meta name="author" content="by Ann,
	published"></head><body><article><p>` + strings.Repeat("Some words about workflows that run for a long time. ", 40) + `</p></article></body></html>`
	pageURL, _ := url.Parse("https://example.com/posts/x")
	a, err := extract.Page([]byte(page), "text/html", pageURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a.Title != "Durable workflows - Blog" || a.Author != "by Ann, published" {
		t.Errorf("title %q, author %q, excerpt %q", a.Title, a.Author, a.Excerpt)
	}
}

// The ways pages name a code block's language all end up after the fence.
func TestCodeLanguage(t *testing.T) {
	const filler = `<p>Enough words around the code for readability to see an article here, sentence after sentence, with commas, so that it scores.</p>`
	tests := []struct{ name, block, want string }{
		{"class on code", `<pre><code class="hljs language-go">x := 1</code></pre>`, "```go\n"},
		{"data-lang on code", `<pre class="chroma"><code data-lang="Rust">let x = 1;</code></pre>`, "```rust\n"},
		{"data-language on pre", `<pre data-language="jsx" class="shiki"><code><span class="line">x</span></code></pre>`, "```jsx\n"},
		{"wrapper class", `<div class="highlight highlight-source-shell"><pre>ls</pre></div>`, "```shell\n"},
		{"nothing", `<pre class="shiki golang-ish"><code class="slang-x">x</code></pre>`, "```\n"},
		{"wrapper of two", `<div class="lang-en"><pre>a</pre><pre>b</pre></div>`, "```\n"},
		{"unsafe name", "<pre data-lang=\"go`\nx\"><code>x</code></pre>", "```\n"},
	}
	pageURL, _ := url.Parse("https://example.com/post")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page := `<html><body><article><h1>Title</h1>` + strings.Repeat(filler, 5) + tt.block + strings.Repeat(filler, 5) + `</article></body></html>`
			a, err := extract.Page([]byte(page), "text/html", pageURL, nil)
			if err != nil {
				t.Fatal(err)
			}
			i := strings.Index(a.Markdown, "```")
			if i < 0 || !strings.HasPrefix(a.Markdown[i:], tt.want) {
				t.Errorf("want fence %q in:\n%s", tt.want, a.Markdown)
			}
		})
	}
}

// What pages add for their own display does not show up as text.
func TestTidy(t *testing.T) {
	const filler = `<p>Enough words around the part under test for readability to see an article here, sentence after sentence, with commas, so that it scores.</p>`
	tests := []struct {
		name, part string
		want, not  []string
	}{
		{"empty heading anchor", `<h2 id="a"><a href="#a"></a>Alpha</h2>`, []string{"## Alpha\n"}, []string{"](#a)"}},
		{"heading mark", `<h2 id="b">Beta<a href="#b" title="Link">¶</a></h2>`, []string{"## Beta\n"}, []string{"¶"}},
		{"heading label", `<h2 id="c"><a href="#c">Copy link</a>Gamma</h2>`, []string{"## Gamma\n"}, []string{"Copy"}},
		{"heading is the link", `<h2><a href="#d">Delta</a></h2>`, []string{"## Delta\n"}, []string{"](#d)"}},
		{"other link in heading", `<h2 id="e">Epsilon <a href="#note">see note</a></h2>`, []string{"[see note](#note)"}, nil},
		{"line numbers", `<table><tr><td><pre>1
2
3</pre></td><td><pre><code data-lang="go">a
b
c</code></pre></td></tr></table>`, []string{"```go\na\nb\nc\n```"}, []string{"1\n2"}},
		{"one line number", `<table><tr><td><pre>1</pre></td><td><pre>only</pre></td></tr></table>`, []string{"```\nonly\n```"}, []string{"```\n1\n```"}},
		{"a number as code", `<pre>42</pre>`, []string{"```\n42\n```"}, nil},
		{"break in cell", `<table><thead><tr><th>Bad</th><th>Better</th></tr></thead><tbody><tr><td><code>a_b</code><br><code>c_d</code></td><td>camel</td></tr></tbody></table>`,
			[]string{"| Bad", "| `a_b` `c_d`"}, nil},
		{"footnote marker", `<p>A claim<sup><a href="#fn1">12</a></sup> and x<sup>2</sup> and the 1<sup>st</sup>.</p>`, []string{"[¹²](#fn1)", "x²", "1st"}, nil},
		{"heading in a heading", `<h1><div><h2 id="n"><a href="#n">#</a>Nested</h2></div></h1>`, []string{"Nested"}, []string{"](#n)"}},
		{"break and newline in code", "<pre><code>a<br>\nb<br>\n<br>\nc</code></pre>", []string{"```\na\nb\n\nc\n```"}, nil},
		{"line per div in code", "<pre><code><div>a</div>\n<div>b</div><div><br></div><div>c</div></code></pre>", []string{"```\na\nb\n\nc\n```"}, nil},
		{"line per div ending in a newline", "<pre><div><div><span>a</span>\n</div></div><div><div><span>b</span>\n</div></div><div><div><span>c</span></div></div></pre>", []string{"```\na\nb\nc\n```"}, nil},
		{"line per span in code", "<pre><code><span class=\"line\">a</span>\n<span class=\"line\">b</span></code></pre>", []string{"```\na\nb\n```"}, nil},
		{"marker in code", `<pre>x<sup>2</sup> = 4</pre>`, []string{"x2 = 4"}, nil},
		{"empty link", `<p>Before <a href="https://example.com/big.png"><svg></svg></a> after.</p>`, []string{"Before"}, []string{"big.png"}},
	}
	pageURL, _ := url.Parse("https://example.com/post")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page := `<html><body><article><h1>Title</h1>` + strings.Repeat(filler, 5) + tt.part + strings.Repeat(filler, 5) + `</article></body></html>`
			a, err := extract.Page([]byte(page), "text/html", pageURL, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range tt.want {
				if !strings.Contains(a.Markdown, w) {
					t.Errorf("want %q in:\n%s", w, a.Markdown)
				}
			}
			for _, n := range tt.not {
				if strings.Contains(a.Markdown, n) {
					t.Errorf("want no %q in:\n%s", n, a.Markdown)
				}
			}
		})
	}
}

func TestCanonical(t *testing.T) {
	for page, want := range map[string]string{
		`<html><head><link rel="canonical" href="https://example.com/a/"></head></html>`: "https://example.com/a/",
		`<html><head><link rel="canonical" href="/a/"></head></html>`:                    "",
		`<html><head><link rel="stylesheet" href="https://example.com/a.css"></head>`:    "",
	} {
		if got := extract.Canonical([]byte(page)); got != want {
			t.Errorf("Canonical(%s) = %q, want %q", page, got, want)
		}
	}
}
