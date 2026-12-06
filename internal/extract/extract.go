// Package extract turns a fetched page into an article: readability picks
// the main content, its images are handed to the caller to store, and the
// result is converted to markdown.
package extract

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"codeberg.org/readeck/go-readability/v2"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/strikethrough"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/net/html/charset"
)

// ErrNoContent means readability found no article on the page.
var ErrNoContent = errors.New("extract: no readable content")

// Article is what was extracted from a page.
type Article struct {
	Title   string
	Site    string
	Author  string
	Excerpt string
	// Published is nil when the page does not say.
	Published *time.Time
	Markdown  string
	WordCount int
}

// Images receives the absolute URLs of the article's images and returns
// the src each is to be shown with. Images missing from the result are
// dropped.
type Images func(urls []string) map[string]string

// Page extracts the article from a page. contentType is the response's,
// for its charset; pageURL is where the page was fetched from (after
// redirects), for resolving relative links.
func Page(body []byte, contentType string, pageURL *url.URL, images Images) (Article, error) {
	r, err := charset.NewReader(bytes.NewReader(body), contentType)
	if err != nil {
		return Article{}, fmt.Errorf("extract: decode: %w", err)
	}
	doc, err := html.Parse(r)
	if err != nil {
		return Article{}, fmt.Errorf("extract: parse: %w", err)
	}
	parser := readability.NewParser()
	art, err := parser.ParseAndMutate(doc, pageURL)
	if err != nil {
		return Article{}, fmt.Errorf("extract: readability: %w", err)
	}
	if art.Node == nil {
		return Article{}, ErrNoContent
	}

	rewriteImages(art.Node, pageURL, images)

	conv := converter.NewConverter(converter.WithPlugins(
		base.NewBasePlugin(),
		commonmark.NewCommonmarkPlugin(),
		strikethrough.NewStrikethroughPlugin(),
		table.NewTablePlugin(),
	))
	md, err := conv.ConvertNode(art.Node)
	if err != nil {
		return Article{}, fmt.Errorf("extract: markdown: %w", err)
	}

	a := Article{
		Title:     oneLine(art.Title()),
		Site:      oneLine(art.SiteName()),
		Author:    oneLine(art.Byline()),
		Excerpt:   oneLine(art.Excerpt()),
		Markdown:  strings.TrimSpace(string(md)),
		WordCount: countWords(art.Node),
	}
	if a.Site == "" {
		a.Site = strings.TrimPrefix(pageURL.Hostname(), "www.")
	}
	if a.Title == "" {
		a.Title = pageURL.Hostname() + pageURL.EscapedPath()
	}
	if t, err := art.PublishedTime(); err == nil && !t.IsZero() {
		a.Published = &t
	}
	if a.Markdown == "" {
		return Article{}, ErrNoContent
	}
	return a, nil
}

// rewriteImages points every img at the src images returns for it and
// removes the rest, along with srcset and picture sources: only the one
// stored copy is shown.
func rewriteImages(root *html.Node, pageURL *url.URL, images Images) {
	var imgs []*html.Node
	var drop []*html.Node
	walk(root, func(n *html.Node) {
		switch n.DataAtom {
		case atom.Img:
			imgs = append(imgs, n)
		case atom.Source:
			drop = append(drop, n)
		}
	})
	srcs := map[*html.Node]string{}
	var urls []string
	seen := map[string]bool{}
	for _, n := range imgs {
		src := imageSrc(n, pageURL)
		if src == "" {
			drop = append(drop, n)
			continue
		}
		srcs[n] = src
		if !seen[src] {
			seen[src] = true
			urls = append(urls, src)
		}
	}
	var local map[string]string
	if len(urls) > 0 {
		local = images(urls)
	}
	for n, src := range srcs {
		to, ok := local[src]
		if !ok {
			drop = append(drop, n)
			continue
		}
		setAttr(n, "src", to)
		removeAttr(n, "srcset")
		removeAttr(n, "sizes")
	}
	for _, n := range drop {
		if n.Parent != nil {
			n.Parent.RemoveChild(n)
		}
	}
}

// imageSrc returns the absolute http(s) URL an img shows: its src, else the
// first candidate of its srcset.
func imageSrc(n *html.Node, pageURL *url.URL) string {
	src := strings.TrimSpace(attr(n, "src"))
	if src == "" {
		if f := strings.Fields(attr(n, "srcset")); len(f) > 0 {
			src = strings.TrimSuffix(f[0], ",")
		}
	}
	if src == "" {
		return ""
	}
	u, err := pageURL.Parse(src)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "" // data: placeholders and the like
	}
	u.Fragment = ""
	return u.String()
}

func countWords(root *html.Node) int {
	n := 0
	walk(root, func(node *html.Node) {
		if node.Type == html.TextNode {
			n += len(strings.Fields(node.Data))
		}
	})
	return n
}

func walk(n *html.Node, fn func(*html.Node)) {
	fn(n)
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c, fn)
	}
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func setAttr(n *html.Node, key, val string) {
	for i, a := range n.Attr {
		if a.Key == key {
			n.Attr[i].Val = val
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: key, Val: val})
}

func removeAttr(n *html.Node, key string) {
	for i, a := range n.Attr {
		if a.Key == key {
			n.Attr = append(n.Attr[:i], n.Attr[i+1:]...)
			return
		}
	}
}

// oneLine collapses runs of whitespace, line breaks included, to one space:
// pages wrap titles and bylines across lines in their markup.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
